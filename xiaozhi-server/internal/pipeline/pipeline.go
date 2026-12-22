// Package pipeline 是 dialogue 编排核心：ASR → LLM → TTS，串起三条插槽。
package pipeline

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/local/xiaozhi-server/internal/audio"
	"github.com/local/xiaozhi-server/internal/capability"
	"github.com/local/xiaozhi-server/internal/history"
	"github.com/local/xiaozhi-server/internal/musiccall"
	"github.com/local/xiaozhi-server/internal/session"
	"github.com/local/xiaozhi-server/internal/tool"
)

// Sender 由 protocol 层实现，管线通过它向设备发帧/发音频，避免循环依赖。
type Sender interface {
	SendText(frame any) error
	SendAudio(opus []byte) error
}

// Pipeline 对话编排器。
// TenantLLM 多租户 LLM 解析器：按账号返回专属渠道池。
// 由 tenant.Runtime 实现，用接口解耦避免 pipeline ↔ tenant 循环依赖。
type TenantLLM interface {
	LLMPoolFor(ownerID string) *capability.LLMPool
}

type Pipeline struct {
	caps        *capability.Registry
	tools       *tool.Registry
	tenant      TenantLLM           // 多租户 LLM 解析器；nil 时回退全局 llmPool/路由
	llmPool     *capability.LLMPool // 智能体可选 LLM 渠道池；nil 时始终用全局路由
	codec       audio.Codec
	sender      Sender
	memoryTurns int
	history     *history.Store            // M3: 对话记录；nil 表示不记录
	vadClient   *capability.VADHTTPClient // Silero VAD 端点检测（auto 模式服务端判停）
	musicAudio  capability.MusicAudio     // 音乐直链 → Opus 帧（走 TTS 音频通道，无需专用固件）
	musicCalls  *musiccall.Store          // 音乐调用结构化日志（独立存储）；nil 表示不记录

	// 每会话的音频缓冲与打断信号。
	// 用指针以便 WithSender 克隆管线视图时共享同一把锁（避免 copy lock 竞态）。
	state *pipelineState
}

type pipelineState struct {
	mu        sync.Mutex
	buffers   map[string][]byte
	aborts    map[string]context.CancelFunc
	vad       map[string]*vadSession        // auto 模式的端点检测状态（按 session 隔离）
	deferred  map[string]bool               // 播放/思考期间收到的 listen start：本轮结束后再进入收音
	lastReply map[string]string             // 上一句回复全文，用于回声相似度过滤
	replyAt   map[string]time.Time          // 上一句回复结束时间
	modes     map[string]string             // 最近一次 listen 的 mode，恢复收音时复用
	music     map[string]bool               // 正在播音乐：此时收到 listen start 视为「打断音乐」而非回声
	vadErrAt  map[string]time.Time          // VAD 服务不可达时的告警时间，用于限流打印
	greetings map[string]context.CancelFunc // 欢迎语播报的取消信号（与对话主 abort 隔离）
}

// vadSession 记录一轮 auto 收音的有声/静音统计。
// 设备固件在 mode=auto 下不判停（端侧不判停），改为把静音检测交给服务端；
// 若服务端只等 listen stop 就会一直卡在 listening，用户说话没有任何反应。
type vadSession struct {
	pending     [][]byte // 尚未送给 Python VAD 的 Opus 帧
	voiceFrames int      // 本轮检测到的有声帧数（Python 返回累计）
	frameCount  int      // 本轮总帧数（用于日志抽样）
	lastProb    float64  // 最近一帧的语音概率（Silero speech_prob）
	triggered   bool     // 本轮已判停，避免重复触发
	enabled     bool     // 仅 auto/realtime 模式由服务端判停；manual 等设备发 stop
}

// SetVAD 注入 Silero VAD 客户端。
func (p *Pipeline) SetVAD(v *capability.VADHTTPClient) *Pipeline {
	p.vadClient = v
	return p
}

func New(caps *capability.Registry, tools *tool.Registry, codec audio.Codec, sender Sender, memoryTurns int) *Pipeline {
	return &Pipeline{
		caps:        caps,
		tools:       tools,
		codec:       codec,
		sender:      sender,
		memoryTurns: memoryTurns,
		state: &pipelineState{
			buffers:   make(map[string][]byte),
			aborts:    make(map[string]context.CancelFunc),
			vad:       make(map[string]*vadSession),
			deferred:  make(map[string]bool),
			lastReply: make(map[string]string),
			replyAt:   make(map[string]time.Time),
			modes:     make(map[string]string),
			music:     make(map[string]bool),
			vadErrAt:  make(map[string]time.Time),
			greetings: make(map[string]context.CancelFunc),
		},
	}
}

// SetLLMPool 注入智能体可选 LLM 渠道池。nil 时所有智能体都用全局路由（向后兼容）。
func (p *Pipeline) SetLLMPool(pool *capability.LLMPool) *Pipeline {
	p.llmPool = pool
	return p
}

// SetTenant 注入多租户 LLM 解析器。注入后 llmFor 按会话归属账号取专属渠道池。
func (p *Pipeline) SetTenant(t TenantLLM) *Pipeline {
	p.tenant = t
	return p
}

// SetMusicAudio 注入音乐转码能力。nil 表示不支持点歌出声（只下发 play_url）。
func (p *Pipeline) SetMusicAudio(m capability.MusicAudio) *Pipeline {
	p.musicAudio = m
	return p
}

// SetHistory 注入对话记录存储（M3）。返回自身以便链式调用。
func (p *Pipeline) SetHistory(h *history.Store) *Pipeline {
	p.history = h
	return p
}

// SetMusicCalls 注入音乐调用日志存储（独立文件）。返回自身以便链式调用。
func (p *Pipeline) SetMusicCalls(h *musiccall.Store) *Pipeline {
	p.musicCalls = h
	return p
}

// WithSender 返回一个绑定指定 Sender 的管线视图。
// 每个 WS 连接有自己的 connSender，但共享能力注册中心与缓冲（按 sessionID 隔离）。
// 这样 Run() 里的应答只会发回发起请求的那个设备。
func (p *Pipeline) WithSender(sender Sender) *Pipeline {
	clone := *p
	clone.sender = sender
	return &clone
}

func (p *Pipeline) asr() (capability.ASR, error) { return p.caps.GetASR() }
func (p *Pipeline) tts() (capability.TTS, error) { return p.caps.GetTTS() }

// llmFor 按「会话归属账号 → 该账号的渠道池 → 智能体选择的渠道」返回 LLM。
// 多租户下每个账号有独立渠道池；未注入租户解析器时用全局池（向后兼容）。
// 智能体未指定渠道时，用该账号渠道池的第一个可用渠道；仍不可用才回退全局路由。
func (p *Pipeline) llmFor(sess *session.Context) (capability.LLM, error) {
	ag := sess.GetAgent()
	pool := p.llmPool
	owner := sess.GetOwner()
	if p.tenant != nil {
		if tp := p.tenant.LLMPoolFor(owner); tp != nil {
			pool = tp
		}
	}
	if pool != nil {
		if ag.LLMChannel != "" {
			if l, ok := pool.Get(ag.LLMChannel); ok {
				return l, nil
			}
			log.Printf("[pipeline] 会话 %s 账号 %s 的渠道 %s 不可用，尝试默认渠道", sess.SessionID, owner, ag.LLMChannel)
		}
		// 未指定渠道：取该账号第一个可用渠道（多租户去主备后，"默认"即首个渠道）。
		if def := pool.DefaultID(); def != "" {
			if l, ok := pool.Get(def); ok {
				return l, nil
			}
		}
	}
	return p.caps.GetLLM()
}

// synthesize 按会话绑定的智能体音色与 TTS 引擎合成一句话。
// 优先级：智能体 TTS 引擎/音色 → 全局默认；实现不支持请求级参数时自动回退。
func (p *Pipeline) synthesize(ctx context.Context, tts capability.TTS, sess *session.Context, text string) (<-chan []byte, error) {
	ag := sess.GetAgent()
	if ag.TTSEngine != "" {
		if et, ok := tts.(capability.EngineTTS); ok {
			return et.SynthesizeWithEngine(ctx, text, ag.Voice, ag.TTSEngine)
		}
	}
	if ag.Voice != "" {
		if vt, ok := tts.(capability.VoiceTTS); ok {
			return vt.SynthesizeWithVoice(ctx, text, ag.Voice)
		}
	}
	return tts.Synthesize(ctx, text)
}

// OnListen 处理 listen 帧：start 开始收音频，stop 触发一轮对话。
func (p *Pipeline) OnListen(ctx context.Context, sess *session.Context, state, mode string) error {
	switch state {
	case "start", "detect":
		// 防回声自触发：TTS 播放/LLM 思考期间，设备扬声器声音会被麦克风拾回，
		// 端侧可能误判为用户唤醒而发 listen start。此时不能立刻进收音（会把
		// 自己的声音当用户语音，形成“自己说话把自己打断”的循环）。
		//
		// 但也**绝不能静默丢弃**：丢掉之后设备仍然认为自己“在收音”并持续推流，
		// 而服务端因为状态不是 listening 会把所有上行帧扔掉，两边状态永久错位。
		// 现象就是「小智只回复第一句，后面再叫它也没反应」——23:39:58 实测日志里
		// TTS 结束后 28ms 就到了 listen start，被冷却期挡掉后再无任何反应。
		// 正解是记下来，等本轮播放结束再进入收音。
		// 音乐播放中收到 listen start：真人必须喊唤醒词才会触发，不是回声。
		// 一首歌几分钟，若按回声逻辑压到播放结束，用户等于被锁在外面。
		// 这里直接打断本轮（停音乐），并记 deferred 让 Run 收尾时立刻进入收音。
		p.state.mu.Lock()
		st := sess.GetState()
		if st == session.StateThinking || st == session.StateSpeaking {
			if mode != "" {
				p.state.modes[sess.SessionID] = mode
			}
			p.state.deferred[sess.SessionID] = true
			// Cancel this turn only. Run owns the transition back to listening.
			var interrupt context.CancelFunc
			if p.state.music[sess.SessionID] {
				interrupt = p.state.aborts[sess.SessionID]
			}
			p.state.mu.Unlock()
			if interrupt != nil {
				interrupt()
				log.Printf("[pipeline] 会话 %s 唤醒打断音乐", sess.SessionID)
			}
			return nil
		}
		p.state.mu.Unlock()
		// 播放刚结束的瞬间也照常进收音：残留尾音交给 VAD 峰值门槛 + 回声相似度
		// 过滤去挡。用“拒绝进收音”来挡回声，代价就是设备在听、服务端聋了。
		p.enterListening(ctx, sess, mode, "")
	case "stop":
		sess.SetState(session.StateThinking)
		p.state.mu.Lock()
		pcm := p.state.buffers[sess.SessionID]
		delete(p.state.buffers, sess.SessionID)
		if v := p.state.vad[sess.SessionID]; v != nil {
			v.triggered = true
			v.pending = nil
		}
		p.state.mu.Unlock()
		// 同步执行一轮；若中途 abort 则 ctx 被取消
		return p.Run(ctx, sess, pcm)
	default:
		log.Printf("[pipeline] 未知 listen state=%s", state)
	}
	return nil
}

// enterListening 进入收音：清空上行缓冲、重建 VAD 会话、清掉 Python 侧 VAD 状态。
//
// 所有“该开始听用户说话”的路径都收敛到这里（终端 listen start、播放结束时
// 兑现延后的 listen、本轮提前结束后恢复收音），保证状态机只有一处出口，
// 不会出现“设备在听、服务端以为在说”的错位。
func (p *Pipeline) enterListening(ctx context.Context, sess *session.Context, mode, reason string) {
	p.state.mu.Lock()
	// 用户开口：立即停止欢迎语播报，避免欢迎语和用户语音叠在一起。
	if g := p.state.greetings[sess.SessionID]; g != nil {
		g()
		delete(p.state.greetings, sess.SessionID)
	}
	p.state.buffers[sess.SessionID] = nil
	p.state.modes[sess.SessionID] = mode
	// manual 模式由设备松键发 stop；auto/realtime 才由服务端 VAD 判停
	autoVAD := mode == "auto" || mode == "realtime"
	p.state.vad[sess.SessionID] = &vadSession{enabled: autoVAD}
	p.state.mu.Unlock()
	// 新一轮收音：清空 Python 侧 VAD 状态（hidden/context/静音计时）
	if autoVAD && p.vadClient != nil {
		p.vadClient.Reset(ctx, sess.SessionID)
	}
	sess.SetState(session.StateListening)
	log.Printf("[pipeline] 会话 %s 开始收音 mode=%s%s", sess.SessionID, mode, reason)
}

// looksLikeEcho 判断这次识别结果是不是刚播放内容的残片。
//
// 设备 aec:false，尾音偶尔能越过 VAD 峰值门槛，识别出来就是我们自己刚说过的话。
// 用字重合率和上一句回复比对：真回声是回复的子串，重合率接近 1；用户新问一句
// 重合率很低。短句（<4 字）不参与判断，避免「你是谁」这种被误杀。
func (p *Pipeline) looksLikeEcho(sess *session.Context, text string) bool {
	p.state.mu.Lock()
	reply := p.state.lastReply[sess.SessionID]
	at := p.state.replyAt[sess.SessionID]
	p.state.mu.Unlock()
	if reply == "" || at.IsZero() || time.Since(at) > echoGuardWindow {
		return false
	}
	spoken := speakableRunes(text)
	if len(spoken) < 4 {
		return false
	}
	pool := make(map[rune]int, 64)
	for _, r := range speakableRunes(reply) {
		pool[r]++
	}
	hit := 0
	for _, r := range spoken {
		if pool[r] > 0 {
			pool[r]--
			hit++
		}
	}
	return float64(hit)/float64(len(spoken)) >= echoMinOverlap
}

// AppendAudio 追加上行音频帧（Opus）。由 WS 层在收到二进制帧时调用。
//
// 每帧前面加 2 字节大端长度前缀，保留帧边界。Opus 是变长帧，把帧直接拼起来
// 会让下游无法拆分（sherpa-http 的 Opus 解码必须逐帧进行）。长度前缀在小端序
// 机器上也保持大端写入，Python 侧按同样的 2 字节大端解析。
// 返回 true 表示本轮已达帧数或字节上限，调用方应结束本轮收音。
func (p *Pipeline) AppendAudio(sess *session.Context, opus []byte) bool {
	p.state.mu.Lock()
	defer p.state.mu.Unlock()
	v := p.state.vad[sess.SessionID]
	if v == nil || v.triggered || len(opus) == 0 {
		return false
	}
	buf := p.state.buffers[sess.SessionID]
	n := len(opus)
	if n > 0xFFFF || len(buf)+2+n > maxAudioBytes || v.frameCount >= maxAudioFrames {
		return true
	}
	v.frameCount++
	buf = append(buf, byte(n>>8), byte(n))
	buf = append(buf, opus...)
	p.state.buffers[sess.SessionID] = buf

	// auto 模式：把帧暂存，由 CheckVAD 定时批量送 Python Silero VAD 检测。
	// 不用帧大小判断——真机固定码率下静音帧也有 ~147 字节，完全不可靠。
	if v.enabled && p.vadClient != nil {
		v.pending = append(v.pending, append([]byte(nil), opus...))
	}
	return len(buf) >= maxAudioBytes || v.frameCount >= maxAudioFrames
}

const (
	maxAudioFrames = 2000 // 120 seconds at the negotiated 60 ms per frame.
	maxAudioBytes  = 2 << 20
)

// Release is called once after the connection's final turn has exited.
func (p *Pipeline) Release(sess *session.Context) {
	id := sess.SessionID
	p.state.mu.Lock()
	delete(p.state.buffers, id)
	delete(p.state.aborts, id)
	delete(p.state.vad, id)
	delete(p.state.deferred, id)
	delete(p.state.lastReply, id)
	delete(p.state.replyAt, id)
	delete(p.state.modes, id)
	delete(p.state.music, id)
	delete(p.state.vadErrAt, id)
	if g := p.state.greetings[id]; g != nil {
		g()
		delete(p.state.greetings, id)
	}
	p.state.mu.Unlock()
	if p.vadClient != nil {
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		p.vadClient.Release(ctx, id)
	}
}

// CheckVAD 供 WS 层在 auto 模式轮询：把暂存的帧批量送 Python Silero VAD，
// 检测到"说过话且已静音足够久"时返回 true，由调用方触发一轮 listen stop。
//
// 节流：VAD 推理是 ONNX + Opus 解码，不必每帧都调；攒够 vadBatchFrames 帧
// （约 0.3 秒）送一次，判停延迟增加不到一帧，但 CPU 占用大幅下降。
// silenceFrames 参数保留兼容（Silero 用配置里的静音时长判停，不按帧数）。
func (p *Pipeline) CheckVAD(sess *session.Context, silenceFrames int) bool {
	if p.vadClient == nil {
		return false
	}
	p.state.mu.Lock()
	v := p.state.vad[sess.SessionID]
	if v == nil || !v.enabled || v.triggered || len(v.pending) < vadBatchFrames {
		p.state.mu.Unlock()
		return false
	}
	frames := v.pending
	v.pending = nil
	p.state.mu.Unlock()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	result, err := p.vadClient.Check(ctx, sess.SessionID, frames, false)
	if err != nil {
		// 限流：8001 没起来时每 200ms 就会失败一次，全量打印会把管理台日志刷穿，
		// 反而看不到真正有用的信息。每 5 秒最多记一条。
		now := time.Now()
		p.state.mu.Lock()
		last, ok := p.state.vadErrAt[sess.SessionID]
		shouldLog := !ok || now.Sub(last) >= 5*time.Second
		if shouldLog {
			p.state.vadErrAt[sess.SessionID] = now
		}
		p.state.mu.Unlock()
		if shouldLog {
			log.Printf("[vad] session=%s 检测失败（VAD 服务不可达，请确认 8001 已启动）: %v",
				sess.SessionID, err)
		}
		return false
	}
	p.state.mu.Lock()
	if _, ok := p.state.vadErrAt[sess.SessionID]; ok {
		delete(p.state.vadErrAt, sess.SessionID)
		log.Printf("[vad] session=%s VAD 服务已恢复", sess.SessionID)
	}
	p.state.mu.Unlock()

	p.state.mu.Lock()
	v = p.state.vad[sess.SessionID]
	if v == nil || v.triggered {
		p.state.mu.Unlock()
		return false
	}
	if result.HaveVoice {
		v.voiceFrames++ // 标记本轮检出过语音（每批至少记一次）
	}
	v.lastProb = result.Prob
	if !result.Stop {
		p.state.mu.Unlock()
		return false
	}
	peak, voiceFrames, frameCount := result.PeakProb, result.VoiceFrames, v.frameCount
	// 回声门控：设备 aec:false，播放尾音/底噪也会让 Silero 短暂越阈后判停。
	// 真人说话概率峰值高（实测≈0.9+）、有声帧多；回声两者都极低。
	// 判停帧本身是静音（Prob 常为 0.000），必须用本轮峰值判断。
	if peak < minVoicePeakProb || voiceFrames < minVoiceFrames {
		// 关键：这一轮被否掉时必须把 triggered 复位。
		// 旧实现置 true 后不再复位，AppendAudio 会永久跳过后续帧 ——
		// 一次误判就等于这个会话再也听不到人说话，用户后面怎么叫都没反应。
		v.triggered = false
		v.frameCount = 0
		v.voiceFrames = 0
		p.state.buffers[sess.SessionID] = nil
		p.state.mu.Unlock()
		log.Printf("[vad] session=%s 忽略疑似回声判停：peak=%.3f voiceFrames=%d frames=%d（本轮重新开始）",
			sess.SessionID, peak, voiceFrames, frameCount)
		if p.vadClient != nil {
			// 同时清掉 Python 侧静音计时，否则它认为“已经静音很久”，下一批又会立刻判停
			p.vadClient.Reset(context.Background(), sess.SessionID)
		}
		return false
	}
	v.triggered = true
	p.state.mu.Unlock()
	log.Printf("[vad] session=%s Silero 判停：prob=%.3f peak=%.3f voiceFrames=%d frames=%d voiceBatches=%d",
		sess.SessionID, result.Prob, peak, voiceFrames, frameCount, v.voiceFrames)
	return true
}

// vadBatchFrames 批量送 VAD 的帧数阈值（每帧 60ms，4 帧约 240ms）。
const vadBatchFrames = 4

// minVoicePeakProb / minVoiceFrames：判定“这轮确实有人说话”的最低门槛。
// 真机回声（aec:false）在实测里 peak≈0.001、有声帧≈0，会被这里挡掉；
// 真人说话 peak≈0.9+、有声帧几十，不受影响。
const (
	minVoicePeakProb = 0.6
	minVoiceFrames   = 5 // 5 帧 × 32ms ≈ 160ms 以上的连续语音
	// echoGuardWindow 回复结束后多久内的识别结果要做回声相似度校验
	echoGuardWindow = 3 * time.Second
	// echoMinOverlap 与上一句回复的字重合率达到多少判为回声
	echoMinOverlap = 0.7
	// toolBroadcastTimeout 工具结果二次播报的 LLM 等待上限。
	// 天气/时间等工具结果本身已是完整播报文本，第二轮只做口语润色；
	// 网关对「长历史 + tool_calls 回灌」推理首字实测 7-15s、偶发卡满 60s。
	// 第二轮已改为丢弃历史的轻量润色（首字 3-5s），8s 足够覆盖并留余量；
	// 超时即走兜底播报原生工具结果，用户不会长久静默。
	toolBroadcastTimeout = 8 * time.Second
)

// SpeakGreeting 播报智能体欢迎语：直接 TTS 合成下发给设备，不经过 LLM。
// 由 WS 在 hello 帧后异步调用；用户随时开口（listen start）会经由 OnAbort 打断。
// greeting 为空或 TTS 不可用时静默返回，不影响连接。
func (p *Pipeline) SpeakGreeting(parent context.Context, sess *session.Context) error {
	// 防御：sender 未绑定（如误用未 WithSender 的管线视图）时直接跳过，杜绝 nil panic。
	if p.sender == nil {
		return nil
	}
	text := strings.TrimSpace(sess.GetAgent().Greeting)
	if text == "" {
		return nil
	}
	tts, err := p.tts()
	if err != nil {
		return err
	}
	ctx, cancel := context.WithCancel(parent)
	defer cancel()
	// 欢迎语用独立取消通道：用户开口（enterListening）或断开（Release）会取消它，
	// 但不会与对话主 abort 互相踩踏。
	p.state.mu.Lock()
	if old := p.state.greetings[sess.SessionID]; old != nil {
		old()
	}
	p.state.greetings[sess.SessionID] = cancel
	p.state.mu.Unlock()
	defer func() {
		p.state.mu.Lock()
		delete(p.state.greetings, sess.SessionID)
		p.state.mu.Unlock()
	}()

	_ = p.sender.SendText(newTTSFrame(sess.SessionID, "start", ""))
	ttsStarted := false
	stream, err := p.synthesize(ctx, tts, sess, text)
	if err != nil {
		_ = p.sender.SendText(newTTSFrame(sess.SessionID, "stop", ""))
		return fmt.Errorf("欢迎语合成: %w", err)
	}
	for opus := range stream {
		if ctx.Err() != nil {
			break
		}
		ttsStarted = true
		_ = p.sender.SendAudio(opus)
		select {
		case <-time.After(ttsFrameInterval):
		case <-ctx.Done():
		}
	}
	if ttsStarted {
		_ = p.sender.SendText(newTTSFrame(sess.SessionID, "stop", ""))
	}
	return nil
}

// OnAbort 打断：取消当前会话正在跑的对话 goroutine，停止 TTS。
func (p *Pipeline) OnAbort(sess *session.Context, reason string) {
	p.state.mu.Lock()
	cancel := p.state.aborts[sess.SessionID]
	delete(p.state.aborts, sess.SessionID)
	delete(p.state.buffers, sess.SessionID)
	delete(p.state.vad, sess.SessionID)
	p.state.mu.Unlock()
	if cancel != nil {
		cancel()
		log.Printf("[pipeline] 会话 %s 被打断 reason=%s", sess.SessionID, reason)
	}
	sess.SetState(session.StateIdle)
}

// Run 一轮完整对话：ASR → LLM → TTS。真实设备路径，上行 Opus 音频经 ASR 识别。
func (p *Pipeline) Run(parent context.Context, sess *session.Context, audioIn []byte) error {
	return p.run(parent, sess, audioIn, "")
}

// RunText 调试文字对话：跳过解码与 ASR，把 text 当作用户这句话直接注入。
// 从字幕下发、历史记录、LLM、工具调用到 TTS，后续流程与 Run 完全一致。
// 供管理台「文字调试台」通过 WS text 帧调用，方便不开设备/不录音地调试后台。
func (p *Pipeline) RunText(parent context.Context, sess *session.Context, text string) error {
	return p.run(parent, sess, nil, text)
}

// run 是 Run / RunText 的共用实现。injectedText 非空表示文字直入（跳过 ASR）。
func (p *Pipeline) run(parent context.Context, sess *session.Context, audioIn []byte, injectedText string) error {
	// M3: 本轮对话记录——无论正常完成还是中途被打断，都写入一条记录。
	start := time.Now()
	var userText string
	var assistantText string
	var toolCalls []history.ToolCallRecord
	var speakerID string

	// 文字直入模式不需要 ASR；但仍需 LLM / TTS 走完同一条链路。
	// asr 在音频分支里按需获取，避免调试环境没选 ASR 时也报错。
	var asr capability.ASR
	if injectedText == "" {
		var err error
		asr, err = p.asr()
		if err != nil {
			return err
		}
	}
	llm, err := p.llmFor(sess)
	if err != nil {
		return err
	}
	tts, err := p.tts()
	if err != nil {
		return err
	}

	// 耗时统计：贯穿整轮，结束时汇总成一行日志（显示在管理台运行日志页）。
	tm := newRunTiming(sess.SessionID)
	defer tm.summary()

	// 每轮独立 ctx，供 abort 取消
	ctx, cancel := context.WithCancel(parent)
	p.state.mu.Lock()
	if old := p.state.aborts[sess.SessionID]; old != nil {
		old()
	}
	p.state.aborts[sess.SessionID] = cancel
	p.state.mu.Unlock()
	defer func() {
		cancel()
		p.state.mu.Lock()
		delete(p.state.aborts, sess.SessionID)
		p.state.mu.Unlock()
	}()

	// M3：对话记录 defer 在 cancel defer 之后注册 → LIFO 先执行，
	// 此时 ctx.Err() 尚未被上面的 cancel() 污染，能准确判断是否被打断。
	defer func() {
		if ctx.Err() != nil {
			tm.setFlag("被打断")
		}
		if p.history == nil || userText == "" {
			return
		}
		rec := history.Record{
			Time:        start,
			OwnerID:     sess.GetOwner(),
			DeviceID:    sess.DeviceID,
			SessionID:   sess.SessionID,
			SpeakerID:   speakerID,
			UserText:    userText,
			ToolCalls:   toolCalls,
			LatencyMS:   time.Since(start).Milliseconds(),
			Interrupted: ctx.Err() != nil,
			Timing:      tm.snapshot(), // 分段耗时：性能分析页的数据来源
		}
		// assistantText 由循环内赋值，此处通过闭包捕获（见函数末尾声明）
		rec.AssistantText = assistantText
		if err := p.history.Append(rec); err != nil {
			log.Printf("[pipeline] 写对话记录失败: %v", err)
		}
	}()

	// 兜底恢复收音：本轮若没走到 TTS（识别为空、判为回声、上游报错）就返回，
	// 会话状态会停在 Thinking，而设备认为自己还在收音、持续推流 ——
	// 服务端此时丢弃所有上行帧，用户再叫也没反应。统一在这里恢复。
	// 注意：本 defer 注册早于下面的 TTS 结束 defer，LIFO 下最后执行，
	// 因此不会覆盖“兑现延后 listen”的结果。
	completed := false
	defer func() {
		if completed || ctx.Err() != nil {
			return
		}
		p.state.mu.Lock()
		mode := p.state.modes[sess.SessionID]
		delete(p.state.deferred, sess.SessionID)
		p.state.mu.Unlock()
		if mode == "" {
			mode = "auto"
		}
		p.enterListening(parent, sess, mode, "（本轮提前结束，恢复收音）")
	}()

	// 1. 得到用户这句话：音频路径经解码 + ASR；文字直入路径直接采用注入文本。
	var text string
	var t time.Time // 分阶段计时用，文字直入时保持零值不影响后续
	if injectedText != "" {
		text = strings.TrimSpace(injectedText)
		tm.setASR(0)
		tm.stage("输入", "文字直入（跳过解码/ASR）")
	} else {
		// ASR：上行 Opus → PCM → 文字（codec 为 noop 时透传）
		t = time.Now()
		pcm, err := p.codec.DecodeToPCM(ctx, audioIn)
		if err != nil {
			return fmt.Errorf("音频解码: %w", err)
		}
		tm.setDecode(time.Since(t))

		t = time.Now()
		text, err = asr.Transcribe(ctx, pcm, 16000)
		if err != nil {
			return fmt.Errorf("语音识别: %w", err)
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		tm.setASR(time.Since(t))
		tm.stage("ASR", fmt.Sprintf("解码 %dms 识别 %dms：%q", tm.decodeMS, tm.asrMS, text))
		// 回声/底噪的 ASR 结果常是「。」「，」这类纯标点。即使漏过 VAD 门控，
		// 也不能让它触发 LLM→TTS，否则设备就“自己跟自己说话”。
		if text == "" || !hasSpeakable(text) {
			tm.setFlag("识别为空")
			log.Printf("[pipeline] 会话 %s 识别为空/纯标点(%q)，跳过", sess.SessionID, text)
			return nil
		}
		// 回声二次过滤：设备 aec:false，尾音偶尔能越过 VAD 峰值门槛，识别出来就是
		// 我们刚说过的话的残片。命中就丢弃（不显示字幕、不进 LLM/TTS），
		// 避免“自己跟自己说话”。
		if p.looksLikeEcho(sess, text) {
			tm.setFlag("判为回声")
			log.Printf("[pipeline] 会话 %s 判为回声（与上一句回复高度重合），丢弃：%s", sess.SessionID, text)
			return nil
		}
	}
	if text == "" {
		tm.setFlag("输入为空")
		log.Printf("[pipeline] 会话 %s 文字为空，跳过", sess.SessionID)
		return nil
	}
	log.Printf("[pipeline] 会话 %s STT: %s", sess.SessionID, text)
	_ = p.sender.SendText(newSTTFrame(sess.SessionID, text)) // 显示字幕
	sess.AddMessage("user", text)
	userText = text // M3: 记录用户原话

	// 2. S2 插槽：读取说话人身份（M1/M2 为空，不影响行为）
	speakerID, _ = sess.GetSpeaker()

	// 3. 构造 LLM 请求：system prompt（含 speaker_id 分支）+ 历史 + 工具列表
	t = time.Now()
	messages := buildMessages(sess, text, speakerID)
	// 功能多选：只把智能体勾选的工具下发给 LLM。features 为空表示全部。
	toolSpecs := p.tools.SpecsFor(sess.GetAgent().Features)
	tm.setBuild(time.Since(t))

	// 4. TTS 流水线：LLM 边出字边分句 → 后台串行合成 → 音频队列按序下发。
	//
	// 两个失败过的极端都要避开：
	//   - 每字合成：edge-tts 每次 1.3~1.5s 网络往返（重建 WebSocket + ffmpeg
	//     编码），一个字一次就是“一字一顿”。
	//   - 整段合成：要等 LLM 全部生成完 + 一次合成，长回复（讲个故事）首字
	//     延迟十几秒，设备端等待超时会直接断开（日志 01:17:42 实测）。
	// 正解是把「合成」和「播放」流水线化：句子 N 正在设备上播放时，句子 N+1
	// 已在后台合成。中文一句约 3~5 秒音频，合成 1.5 秒跟得上，间隙被隐藏。
	sess.SetState(session.StateSpeaking)
	ttsStarted := false
	defer func() {
		if ttsStarted {
			_ = p.sender.SendText(newTTSFrame(sess.SessionID, "stop", ""))
		}
		if completed || ttsStarted {
			p.state.mu.Lock()
			// 记下这一句回复，供回声相似度过滤比对
			p.state.lastReply[sess.SessionID] = assistantText
			p.state.replyAt[sess.SessionID] = time.Now()
			deferred := p.state.deferred[sess.SessionID]
			delete(p.state.deferred, sess.SessionID)
			mode := p.state.modes[sess.SessionID]
			p.state.mu.Unlock()
			log.Printf("[pipeline] 会话 %s TTS 结束", sess.SessionID)
			// 播放期间设备发过来的 listen start 现在可以兑现了：
			// 设备一直守在收音状态并推流，这里直接把服务端补上，两边不再错位。
			if deferred && parent.Err() == nil {
				if mode == "" {
					mode = "auto"
				}
				p.enterListening(parent, sess, mode, "（播放结束，兑现播放期间收到的 listen）")
			}
		}
	}()

	synthCh := make(chan string, 16)  // 待合成句子（有序）
	audioCh := make(chan []byte, 512) // 待下发 Opus 帧（有序：TTS 在前，音乐在后）

	// 音乐/故事帧：工具调用一返回就开始后台转码，与第二轮 LLM 播报并行，
	// 避免「正在为你播放」说完后干等几秒才出声音。
	var musicCh chan musicFrames
	var storyPlayback bool

	// TTS worker：串行合成，保证句子顺序（并发调 edge-tts 易触发令牌冲突）。
	var synthWG sync.WaitGroup
	synthWG.Add(1)
	go func() {
		defer synthWG.Done()
		// 注意：这里不再 close(audioCh)。音乐帧要在这个 worker 收工之后
		// 追加到同一个队列，由 Run 末尾统一关闭。
		for text := range synthCh {
			if ctx.Err() != nil {
				return
			}
			// 首句：记录「入队 → 拿到第一帧」延迟（用户感知最敏感的首响）。
			synthStart := time.Now()
			firstFrame := true
			audioStream, err := p.synthesize(ctx, tts, sess, text)
			if err != nil {
				log.Printf("[pipeline] TTS 失败: %v", err)
				continue
			}
			for opus := range audioStream {
				if firstFrame {
					firstFrame = false
					tm.addTTSSynth(time.Since(synthStart)) // 合成耗时到首帧
					if enqueuedAt := tm.firstEnqueueAt(); !enqueuedAt.IsZero() {
						tm.setTTSFirst(time.Since(enqueuedAt))
					}
				}
				tm.addChunk()
				select {
				case audioCh <- opus:
				case <-ctx.Done():
					return
				}
			}
		}
	}()

	// 下发 worker：按 60ms/帧的实时节奏发，与合成并行。
	//
	// 必须控速：设备端（ESP32）播放缓冲有限，全速灌几百帧会丢帧/尾部被
	// tts stop 截断——这就是“一句话说不完整”的直接原因。按实时节奏发，
	// 缓冲始终浅，发完最后一帧设备也刚好播完，stop 不会截尾。
	var sendWG sync.WaitGroup
	sendWG.Add(1)
	go func() {
		defer sendWG.Done()
		sendStart := time.Now()
		defer func() { tm.setSend(time.Since(sendStart)) }()
		for opus := range audioCh {
			if ctx.Err() != nil {
				continue // 已打断：排空队列即可，避免阻塞 synth worker
			}
			_ = p.sender.SendAudio(opus)
			select {
			case <-time.After(ttsFrameInterval):
			case <-ctx.Done():
				return
			}
		}
	}()

	// Every return path, including first-round LLM errors, must stop both workers.
	// Drain synthesis before closing audio because the synthesizer produces audio.
	finishSynth := sync.OnceFunc(func() { close(synthCh); synthWG.Wait() })
	finishAudio := sync.OnceFunc(func() { close(audioCh); sendWG.Wait() })
	defer finishAudio()
	defer finishSynth()

	var pending strings.Builder
	enqueue := func(text string) {
		text = strings.TrimSpace(text)
		if ctx.Err() != nil || text == "" || !hasSpeakable(text) {
			return
		}
		tm.markFirstEnqueue()
		if !ttsStarted {
			_ = p.sender.SendText(newTTSFrame(sess.SessionID, "start", ""))
			ttsStarted = true
		}
		// sentence_start：把当前整句显示到屏幕（先于音频，字幕不落后）
		_ = p.sender.SendText(newTTSFrame(sess.SessionID, "sentence_start", text))
		select {
		case synthCh <- text:
		case <-ctx.Done():
		}
	}
	flush := func() {
		enqueue(pending.String())
		pending.Reset()
	}

	// 5. LLM ↔ 工具循环（最多两轮）
	//
	// 老实现只跑一轮：模型调用工具后，结果只塞进会话历史，既不回灌给模型，
	// 也不播报 —— 用户听不到任何声音，只在后台看到「工具 music_play 调用失败」。
	// 现在：
	//   第一轮带工具，模型可以发起 function_call；
	//   工具执行完按 assistant(tool_calls) → tool(tool_call_id) 结构回灌；
	//   第二轮不带工具，让模型用一句口语播报结果（避免反复调用形成循环）。
	var toolContent string
	var toolContents []string                // 每个工具的返回文本，给第二轮做完整回灌
	var broadcastCalls []capability.ToolCall // 首轮模型发起的工具调用，第二轮复用其 id/name
	var toolCalled bool
	var toolBroadcastOK bool  // 第二轮「工具结果播报」是否真的输出了文本
	var directSpeech []string // 工具要求原文直接播报（如故事候选列表），不经第二轮模型复述
	for round := 0; round < 2; round++ {
		req := capability.ChatRequest{
			Messages:  messages,
			Tools:     toolSpecs,
			SpeakerID: speakerID,
			OwnerID:   sess.GetOwner(),
			Source:    "pipeline",
			SessionID: sess.SessionID,
			Round:     round + 1,
		}
		if round > 0 {
			// 第二轮只做口语润色：丢弃长历史，用精简消息。
			// 网关对长历史+tool_calls 回灌推理首字 7-15s，精简后 3-5s。
			// toolContent 此时已是工具返回的完整播报文本。
			req.Tools = nil
			req.Messages = buildToolBroadcastMessages(text, broadcastCalls, toolContents)
		}
		llmStart := time.Now()
		// 第一轮用整轮 ctx（可被用户打断）；第二轮「工具结果播报」只做口语润色，
		// 工具结果此时已经拿到，绝不能陪网关一起卡 60s。给它单独套一个短超时，
		// 超时就 break 走下面的兜底播报，用户最多等 toolBroadcastTimeout 就能听到天气/时间。
		llmCtx := ctx
		if round > 0 {
			var cancel context.CancelFunc
			llmCtx, cancel = context.WithTimeout(ctx, toolBroadcastTimeout)
			defer cancel()
		}
		stream, err := llm.Chat(llmCtx, req)
		if err != nil {
			// 失败轮也要计入 LLM 耗时统计：否则网关卡 60s 的那轮在汇总里凭空消失。
			failMS := time.Since(llmStart).Milliseconds()
			tm.addTurn(turnTiming{totalMS: failMS, failed: true})
			tm.stage(fmt.Sprintf("LLM%d-失败", round+1), fmt.Sprintf("耗时 %dms: %v", failMS, err))
			if round == 0 {
				return fmt.Errorf("LLM 调用: %w", err)
			}
			log.Printf("[pipeline] 会话 %s 工具结果播报失败（耗时 %dms）: %v",
				sess.SessionID, failMS, err)
			break
		}

		var calls []capability.ToolCall
		var roundText strings.Builder
		var firstChunkAt time.Time
		for chunk := range stream {
			if ctx.Err() != nil {
				break
			}
			if firstChunkAt.IsZero() {
				firstChunkAt = time.Now()
			}
			if chunk.ToolCall != nil {
				calls = append(calls, *chunk.ToolCall)
				continue
			}
			if chunk.Text == "" {
				continue
			}
			roundText.WriteString(chunk.Text)
			assistantText += chunk.Text
			pending.WriteString(chunk.Text)

			// 分句入队：强终止符取「第一个」切出首句（LLM 一次性给整段时，
			// 若取最后一个会把几个句子并成一大段，首字延迟又变长）；长句再在
			// 逗号处兜底断开。
			buf := pending.String()
			if head, rest, ok := splitAfterFirst(buf, "。！？!?；;\n…"); ok {
				pending.Reset()
				pending.WriteString(rest)
				enqueue(head)
				continue
			}
			if utf8.RuneCountInString(buf) >= ttsFlushRunes {
				if head, rest, ok := splitAfterLast(buf, "，,、：:"); ok {
					pending.Reset()
					pending.WriteString(rest)
					enqueue(head)
				} else {
					flush()
				}
			}
		}
		if ctx.Err() != nil {
			break
		}
		flush()
		if round > 0 && roundText.Len() > 0 {
			toolBroadcastOK = true
		}

		// 本轮 LLM 耗时拆解：首字（发起→首 chunk）、流式（首 chunk→流结束）、总计。
		rt := turnTiming{totalMS: time.Since(llmStart).Milliseconds(), chars: utf8.RuneCountInString(roundText.String())}
		if !firstChunkAt.IsZero() {
			rt.connectMS = firstChunkAt.Sub(llmStart).Milliseconds()
			rt.streamMS = time.Since(firstChunkAt).Milliseconds()
		}
		tm.addTurn(rt)
		tm.stage(fmt.Sprintf("LLM%d", round+1),
			fmt.Sprintf("首字 %dms 流式 %dms 共 %dms / %d字", rt.connectMS, rt.streamMS, rt.totalMS, rt.chars))

		if len(calls) == 0 {
			break
		}

		// 工具调用：assistant 的调用记录必须带 id 进历史，否则回灌的
		// role=tool 消息在严格网关上会被判为“孤立工具结果”直接 400。
		toolCalled = true
		messages = append(messages, capability.Message{
			Role:      "assistant",
			Content:   roundText.String(),
			ToolCalls: calls,
		})
		for _, call := range calls {
			argsJSON, _ := json.Marshal(call.Arguments)
			callRec := history.ToolCallRecord{Name: call.Name, Args: string(argsJSON)}
			var content string
			toolStart := time.Now()
			var res tool.Result
			var callErr error
			// 功能多选：即使 LLM 幻觉调用了未勾选的工具，也在此拦下，不允许执行。
			if !sess.GetAgent().FeatureEnabled(call.Name) {
				callErr = fmt.Errorf("功能「%s」未在当前智能体中启用", call.Name)
				log.Printf("[pipeline] 会话 %s 拦截未启用的工具调用: %s", sess.SessionID, call.Name)
			} else {
				res, callErr = p.tools.Call(ctx, call.Name, call.Arguments, sess)
			}
			toolDur := time.Since(toolStart)
			tm.addTool(call.Name, toolDur)
			if callErr != nil {
				log.Printf("[pipeline] 工具 %s 调用失败: %v", call.Name, callErr)
				callRec.Error = callErr.Error()
				content = "工具调用失败：" + callErr.Error()
			} else {
				callRec.Result = res.Content
				content = res.Content
				if ds, _ := res.Data["direct_speech"].(bool); ds {
					directSpeech = append(directSpeech, content)
				}
				// M3: 工具返回 play_url → 通过 mcp 帧下发，让设备播放拉流地址。
				if playURL, ok := res.Data["play_url"].(string); ok && playURL != "" {
					// 仍下发 play_url：带音乐固件的设备可以直接拉流（音质更好、能暂停切歌）
					_ = p.sender.SendText(newPlayURLFrame(sess.SessionID, playURL, res.Data))
					log.Printf("[pipeline] 会话 %s 已下发 play_url: %s（%v / %v）",
						sess.SessionID, playURL, res.Data["song"], res.Data["singer"])
					// 同时把音频转码成 Opus 帧，等下走 TTS 通道推给普通固件。
					if p.musicAudio != nil && musicCh == nil {
						song, _ := res.Data["song"].(string)
						if song == "" {
							song = "这首"
						}
						maxMS := musicMaxMS
						// 儿童故事单集通常 5~15 分钟：按故事时长放宽截断上限。
						if mt, _ := res.Data["media_type"].(string); mt == "story" {
							storyPlayback = true
							maxMS = storyMaxMS
							if d, ok := res.Data["duration_sec"].(int); ok && d > 0 {
								maxMS = (d + 3) * 1000
							}
						}
						musicCh = make(chan musicFrames, 1)
						go func(u, name string, maxMS int) {
							t0 := time.Now()
							frames, err := p.musicAudio.Frames(ctx, u, maxMS)
							musicCh <- musicFrames{frames: frames, err: err, song: name, cost: time.Since(t0)}
						}(playURL, song, maxMS)
					}
				}
			}
			if content == "" {
				content = "已完成"
			}
			toolCalls = append(toolCalls, callRec) // M3: 记录工具调用

			// 音乐调用结构化日志（独立存储）：只记 music_play，按服务端链路判定成功失败。
			if call.Name == "music_play" && p.musicCalls != nil {
				p.recordMusicCall(sess, userText, call.Arguments, res, callErr, toolDur, content)
			}
			toolContent = content
			toolContents = append(toolContents, content)
			messages = append(messages, capability.Message{
				Role:       "tool",
				Content:    content,
				ToolCallID: call.ID,
			})
		}
		// 工具已给出可直接播报的成稿（如故事候选清单）：跳过第二轮模型润色，
		// 原文入 TTS，避免模型压缩漏项或改写标题。
		if len(directSpeech) > 0 {
			for _, text := range directSpeech {
				assistantText += text
				enqueue(text)
			}
			flush()
			toolBroadcastOK = true
			break
		}
		broadcastCalls = calls // 供第二轮做标准 assistant(tool_calls) → tool 回灌
		log.Printf("[pipeline] 会话 %s 工具调用完成（%d 个），请求模型播报结果", sess.SessionID, len(calls))
	}

	// 工具调用后模型没播报结果（第二轮超时/失败/沉默）时，直接用工具返回的文本播报，
	// 否则用户看到设备动了一下却没有声音。
	// 判定用 toolBroadcastOK 而非 assistantText：第一轮模型可能在 tool_call 前先说了
	// 「我帮你查一下」，此时 assistantText 非空但天气/时间结果并没播，仍必须兜底。
	if toolCalled && !toolBroadcastOK && toolContent != "" {
		log.Printf("[pipeline] 会话 %s 模型未播报工具结果，兜底播报: %s", sess.SessionID, toolContent)
		assistantText = toolContent
		enqueue(toolContent)
		flush()
	}

	finishSynth()

	// 音乐接在播报之后：设备端是同一条音频通路，顺序必须严格
	if musicCh != nil {
		select {
		case mf := <-musicCh:
			if ctx.Err() != nil {
				break
			}
			if mf.err != nil {
				log.Printf("[pipeline] 会话 %s 音乐转码失败: %v（设备不会出声）", sess.SessionID, mf.err)
			} else if len(mf.frames) > 0 {
				p.state.mu.Lock()
				p.state.music[sess.SessionID] = true
				p.state.mu.Unlock()
				totalMS := len(mf.frames) * int(ttsFrameInterval/time.Millisecond)
				log.Printf("[pipeline] 会话 %s 开始播放《%s》：%d 帧 / %.1f 秒（转码耗时 %dms）",
					sess.SessionID, mf.song, len(mf.frames), float64(totalMS)/1000.0, mf.cost.Milliseconds())
				_ = p.sender.SendText(newTTSFrame(sess.SessionID, "sentence_start", "正在播放《"+mf.song+"》"))
			PUSH:
				for i, opus := range mf.frames {
					select {
					case audioCh <- opus:
					case <-ctx.Done():
						log.Printf("[pipeline] 会话 %s 音乐被中途打断，已播 %d/%d 帧", sess.SessionID, i, len(mf.frames))
						break PUSH
					}
				}
			}
		case <-time.After(func() time.Duration {
			if storyPlayback {
				return storyTranscodeTimeout
			}
			return musicTranscodeTimeout
		}()):
			log.Printf("[pipeline] 会话 %s 音乐/故事转码超时，跳过播放", sess.SessionID)
		case <-ctx.Done():
		}
	}

	finishAudio()
	// Queuing the last frame can precede playback by up to 512 frames.
	p.state.mu.Lock()
	delete(p.state.music, sess.SessionID)
	p.state.mu.Unlock()
	tm.stage("下发", fmt.Sprintf("%d 帧 / 耗时 %dms", tm.ttsChunks, tm.sendMS))
	if assistantText != "" {
		sess.AddMessage("assistant", assistantText)
	}
	// 记忆轮数：智能体单独设置时覆盖全局配置。
	memoryTurns := p.memoryTurns
	if ag := sess.GetAgent(); ag.MemoryTurns > 0 {
		memoryTurns = ag.MemoryTurns
	}
	sess.TrimHistory(memoryTurns)
	sess.SetState(session.StateIdle)
	completed = true
	return nil
}

// musicMaxMS 单次点歌最长播放时长。4 分钟足够一首歌，也给设备端缓冲
// 和用户打断留出余地（音乐固件无上限，这里只限制普通固件这条通道）。
const musicMaxMS = 240000

// storyMaxMS 单集故事默认最长播放时长（15 分钟）；工具会按实际 duration_sec 覆盖。
const storyMaxMS = 900000

// musicTranscodeTimeout 转码等待上限：ffmpeg 转 4 分钟 mp3 实测 3~5 秒。
const musicTranscodeTimeout = 45 * time.Second

// storyTranscodeTimeout 故事单集更长，下载 + 转码留更充足的等待时间。
const storyTranscodeTimeout = 180 * time.Second

// musicFrames 转码结果。
type musicFrames struct {
	frames [][]byte
	err    error
	song   string
	cost   time.Duration
}

// ttsFlushRunes 长句兜底阈值：攒够这么多字即使没有句末标点也先合成一段。
// 太小会回到“一字一顿”，太大则首字响应变慢；18 字约等于一口气说半句。
const ttsFlushRunes = 18

// ttsFrameInterval 每帧 Opus 时长（设备 OTA 声明 frame_duration=60ms）。
// 下发节拍必须与之一致，否则设备端缓冲溢出或播放被截断。
const ttsFrameInterval = 60 * time.Millisecond

// hasSpeakable 判断是否含可发音字符（中文/英文/数字）。
// LLM 流式常把「，」「。」单独切成一个 chunk，纯标点喂给 edge-tts 会报错。
func hasSpeakable(s string) bool {
	for _, r := range s {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			return true
		}
	}
	return false
}

// speakableRunes 只保留字母/数字，去掉标点与空白后再比对，
// 免得「，」「。」这类差异拉低回声相似度。
func speakableRunes(s string) []rune {
	out := make([]rune, 0, len(s))
	for _, r := range s {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			out = append(out, r)
		}
	}
	return out
}

// splitAfterFirst 在 set 中第一个匹配字符之后切开：返回含该标点的前半段和剩余部分。
// 用于句末标点：尽快切出首句开播，剩余继续攒（LLM 常一次给整段）。
func splitAfterFirst(s, set string) (head, rest string, ok bool) {
	for i, r := range s {
		if strings.ContainsRune(set, r) {
			width := utf8.RuneLen(r)
			return s[:i+width], s[i+width:], true
		}
	}
	return "", s, false
}

// splitAfterLast 在 set 中最后一个字符之后切开：返回含该标点的前半段和剩余部分。
func splitAfterLast(s, set string) (head, rest string, ok bool) {
	cut, width := -1, 0
	for i, r := range s {
		if strings.ContainsRune(set, r) {
			cut = i
			width = utf8.RuneLen(r)
		}
	}
	if cut < 0 {
		return "", s, false
	}
	return s[:cut+width], s[cut+width:], true
}

// buildMessages 组装 system prompt + 历史 + 当前问题。
// speaker_id 为空时不注入身份句——单人场景行为与无插槽时完全一致。
// buildToolBroadcastMessages 构造第二轮「工具结果播报」用的精简消息。
//
// 背景：网关对「几十条历史 + tool_calls 回灌」推理首字要 7-15s；但第二轮把工具结果
// 塞进 assistant 正文（伪装成模型自己说过的话）时，gpt-6-sol 会把它当成不可信陈述，
// 实测回复「查不到准确时间」「没有训练数据截止时间」甚至无关的设备操作。
// 因此这里丢弃长历史，只保留标准的两条消息：assistant(tool_calls) + tool(tool_call_id)，
// 让模型明确知道这是工具返回的准确结果。只带这一对，不带几十条历史，首字仍是 3-5s。
func buildToolBroadcastMessages(userText string, calls []capability.ToolCall, toolContents []string) []capability.Message {
	// 带上当天日期，模型才能把工具结果里的「12-16」正确对应到用户问的「明天」。
	sys := "你是小智，语音助手。今天是" + time.Now().Format("2006年1月2日") + "。" +
		"工具返回的是系统查询到的准确信息，请照实复述，" +
		"用一句自然、口语化的中文保留全部关键信息（时间、地点、数值、天气现象等），" +
		"不要编造，不要添加额外解释，只输出复述后的这一句话。"
	if len(toolContents) == 0 {
		toolContents = []string{"已完成"}
	}
	msgs := []capability.Message{
		{Role: "system", Content: sys},
		{Role: "user", Content: userText},
	}
	if len(calls) == 0 {
		// 没有工具调用元数据时退化为 user 前缀，至少把结果明确标成工具返回。
		msgs = append(msgs, capability.Message{Role: "user", Content: "工具查询结果：" + strings.Join(toolContents, "；")})
		return msgs
	}
	msgs = append(msgs, capability.Message{Role: "assistant", ToolCalls: calls})
	for i, call := range calls {
		content := "已完成"
		if i < len(toolContents) {
			content = toolContents[i]
		}
		msgs = append(msgs, capability.Message{Role: "tool", Content: content, ToolCallID: call.ID})
	}
	return msgs
}

func buildMessages(sess *session.Context, current, speakerID string) []capability.Message {
	// 智能体角色介绍优先：非空时整段替换内核内置人设；空则沿用默认人设，
	// 保证升级前行为与未配置智能体的设备完全一致。
	ag := sess.GetAgent()
	sys := ""
	if strings.TrimSpace(ag.SystemPrompt) != "" {
		sys = strings.TrimSpace(ag.SystemPrompt)
		if !strings.HasSuffix(sys, "。") && !strings.HasSuffix(sys, "！") && !strings.HasSuffix(sys, "!") {
			sys += "。"
		}
		sys += "\n"
	} else {
		sys = "你是小智，一个简洁友好的语音助手。回答尽量口语化、简短。"
	}
	sys += fmt.Sprintf("今天是%s。", time.Now().Format("2006年1月2日"))
	// 工具使用约定：不写清楚，模型就只是嘴上答应「这就给你播放」而根本不调用工具，
	// 设备端收不到 play_url 帧，表现就是「说了但没声音」。
	// 这段属于系统能力约定，不受智能体人设覆盖影响，始终追加。
	sys += "你有点歌能力。当用户说「播放/放一首/来一首/我想听 XX」时，必须调用 music_play 工具，" +
		"不要仅用文字答应。工具返回结果后，用一句话告诉用户正在播放哪首歌，不要编造歌曲信息；" +
		"如果工具返回失败，如实说明原因并建议换一首。"
	if speakerID != "" {
		sys += fmt.Sprintf("当前说话人是 %s，请据此个性化你的回答。", speakerID)
	}
	msgs := []capability.Message{{Role: "system", Content: sys}}
	for _, h := range sess.HistorySnapshot() {
		msgs = append(msgs, capability.Message{Role: h.Role, Content: h.Content})
	}
	// HistorySnapshot 已包含刚加入的 user 消息，避免重复
	if len(msgs) == 1 || msgs[len(msgs)-1].Content != current {
		msgs = append(msgs, capability.Message{Role: "user", Content: current})
	}
	return msgs
}

// recordMusicCall 把一次 music_play 调用写入独立的结构化日志。
// 成功失败按服务端链路判定：callErr 为空、res.IsError 为假、且 fail_reason 为空 = 成功。
func (p *Pipeline) recordMusicCall(sess *session.Context, userText string, args map[string]any, res tool.Result, callErr error, dur time.Duration, content string) {
	kw, _ := args["keyword"].(string)
	kw = strings.TrimSpace(kw)
	rec := musiccall.Record{
		Time:       time.Now(),
		OwnerID:    sess.GetOwner(),
		UserText:   userText,
		Keyword:    kw,
		DurationMS: dur.Milliseconds(),
	}
	if sess != nil {
		rec.DeviceID = sess.DeviceID
		rec.SessionID = sess.SessionID
		rec.SpeakerID = sess.SpeakerID
	}

	// 从 res.Data 提取结构化字段（成功与部分失败分支都会带）
	if v, ok := res.Data["song"].(string); ok {
		rec.Song = v
	}
	if v, ok := res.Data["singer"].(string); ok {
		rec.Singer = v
	}
	if v, ok := res.Data["source"].(string); ok {
		rec.Platform = v
	}
	if v, ok := res.Data["source_from"].(string); ok {
		rec.SourceFrom = v
	}
	if v, ok := res.Data["play_url"].(string); ok {
		rec.PlayURL = v
	}
	if v, ok := res.Data["stream_id"].(string); ok {
		rec.StreamID = v
	}

	// 失败判定与原因细分
	failReason, _ := res.Data["fail_reason"].(string)
	switch {
	case callErr != nil:
		rec.Success = false
		rec.FailReason = failReason
		if rec.FailReason == "" {
			rec.FailReason = "tool_error"
		}
		rec.Error = callErr.Error()
	case res.IsError || failReason != "":
		rec.Success = false
		rec.FailReason = failReason
		if rec.FailReason == "" {
			rec.FailReason = "tool_error"
		}
		if v, ok := res.Data["error"].(string); ok {
			rec.Error = v
		} else {
			rec.Error = content
		}
	default:
		// 有 play_url 才算真正下发成功
		if rec.PlayURL != "" {
			rec.Success = true
		} else {
			rec.Success = false
			rec.FailReason = "tool_error"
			rec.Error = "工具返回成功但未生成播放地址"
		}
	}

	if err := p.musicCalls.Append(rec); err != nil {
		log.Printf("[pipeline] 写音乐调用日志失败: %v", err)
	}
}

// ---- 帧构造辅助（用 map 避免与 protocol 包循环依赖）----
func newSTTFrame(sid, text string) map[string]any {
	return map[string]any{"type": "stt", "session_id": sid, "text": text}
}
func newTTSFrame(sid, state, text string) map[string]any {
	f := map[string]any{"type": "tts", "session_id": sid, "state": state}
	if text != "" {
		f["text"] = text
	}
	return f
}

// newPlayURLFrame 构造音乐播放指令帧（M3）。
// 对齐 xiaozhi-esp32-music-player 固件的 play_url 工具：
// 设备收到该 mcp 帧后调用其 play_url 能力，从本后台拉流播放。
func newPlayURLFrame(sid, playURL string, meta map[string]any) map[string]any {
	arguments := map[string]any{"url": playURL}
	if song, ok := meta["song"]; ok {
		arguments["song"] = song
	}
	return map[string]any{
		"type":       "mcp",
		"session_id": sid,
		"method":     "tools/call",
		"params": map[string]any{
			"name":      "play_url",
			"arguments": arguments,
		},
	}
}
