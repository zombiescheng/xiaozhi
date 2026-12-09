// Package pipeline 是 dialogue 编排核心：ASR → LLM → TTS，串起三条插槽。
package pipeline

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"sync"
	"time"

	"github.com/local/xiaozhi-server/internal/audio"
	"github.com/local/xiaozhi-server/internal/capability"
	"github.com/local/xiaozhi-server/internal/history"
	"github.com/local/xiaozhi-server/internal/session"
	"github.com/local/xiaozhi-server/internal/tool"
)

// Sender 由 protocol 层实现，管线通过它向设备发帧/发音频，避免循环依赖。
type Sender interface {
	SendText(frame any) error
	SendAudio(opus []byte) error
}

// Pipeline 对话编排器。
type Pipeline struct {
	caps        *capability.Registry
	tools       *tool.Registry
	codec       audio.Codec
	sender      Sender
	memoryTurns int
	history     *history.Store // M3: 对话记录；nil 表示不记录

	// 每会话的音频缓冲与打断信号。
	// 用指针以便 WithSender 克隆管线视图时共享同一把锁（避免 copy lock 竞态）。
	state    *pipelineState
}

type pipelineState struct {
	mu      sync.Mutex
	buffers map[string][]byte
	aborts  map[string]context.CancelFunc
}

func New(caps *capability.Registry, tools *tool.Registry, codec audio.Codec, sender Sender, memoryTurns int) *Pipeline {
	return &Pipeline{
		caps:        caps,
		tools:       tools,
		codec:       codec,
		sender:      sender,
		memoryTurns: memoryTurns,
		state: &pipelineState{
			buffers: make(map[string][]byte),
			aborts:  make(map[string]context.CancelFunc),
		},
	}
}

// SetHistory 注入对话记录存储（M3）。返回自身以便链式调用。
func (p *Pipeline) SetHistory(h *history.Store) *Pipeline {
	p.history = h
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

func (p *Pipeline) asr() (capability.ASR, error)  { return p.caps.GetASR() }
func (p *Pipeline) llm() (capability.LLM, error)  { return p.caps.GetLLM() }
func (p *Pipeline) tts() (capability.TTS, error)  { return p.caps.GetTTS() }

// OnListen 处理 listen 帧：start 开始收音频，stop 触发一轮对话。
func (p *Pipeline) OnListen(ctx context.Context, sess *session.Context, state, mode string) error {
	switch state {
	case "start", "detect":
		p.state.mu.Lock()
		p.state.buffers[sess.SessionID] = nil
		p.state.mu.Unlock()
		sess.SetState(session.StateListening)
		log.Printf("[pipeline] 会话 %s 开始收音 mode=%s", sess.SessionID, mode)
	case "stop":
		sess.SetState(session.StateThinking)
		p.state.mu.Lock()
		pcm := p.state.buffers[sess.SessionID]
		delete(p.state.buffers, sess.SessionID)
		p.state.mu.Unlock()
		// 同步执行一轮；若中途 abort 则 ctx 被取消
		return p.Run(ctx, sess, pcm)
	default:
		log.Printf("[pipeline] 未知 listen state=%s", state)
	}
	return nil
}

// AppendAudio 追加上行音频帧（Opus）。由 WS 层在收到二进制帧时调用。
func (p *Pipeline) AppendAudio(sess *session.Context, opus []byte) {
	p.state.mu.Lock()
	defer p.state.mu.Unlock()
	if _, ok := p.state.buffers[sess.SessionID]; !ok {
		p.state.buffers[sess.SessionID] = nil
	}
	p.state.buffers[sess.SessionID] = append(p.state.buffers[sess.SessionID], opus...)
}

// OnAbort 打断：取消当前会话正在跑的对话 goroutine，停止 TTS。
func (p *Pipeline) OnAbort(sess *session.Context, reason string) {
	p.state.mu.Lock()
	cancel := p.state.aborts[sess.SessionID]
	delete(p.state.aborts, sess.SessionID)
	delete(p.state.buffers, sess.SessionID)
	p.state.mu.Unlock()
	if cancel != nil {
		cancel()
		log.Printf("[pipeline] 会话 %s 被打断 reason=%s", sess.SessionID, reason)
	}
	sess.SetState(session.StateIdle)
}

// Run 一轮完整对话：ASR → LLM → TTS。
func (p *Pipeline) Run(parent context.Context, sess *session.Context, audioIn []byte) error {
	// M3: 本轮对话记录——无论正常完成还是中途被打断，都写入一条记录。
	start := time.Now()
	var userText string
	var assistantText string
	var toolCalls []history.ToolCallRecord
	var speakerID string

	asr, err := p.asr()
	if err != nil {
		return err
	}
	llm, err := p.llm()
	if err != nil {
		return err
	}
	tts, err := p.tts()
	if err != nil {
		return err
	}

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
		if p.history == nil || userText == "" {
			return
		}
		rec := history.Record{
			Time:        start,
			DeviceID:    sess.DeviceID,
			SessionID:   sess.SessionID,
			SpeakerID:   speakerID,
			UserText:    userText,
			ToolCalls:   toolCalls,
			LatencyMS:   time.Since(start).Milliseconds(),
			Interrupted: ctx.Err() != nil,
		}
		// assistantText 由循环内赋值，此处通过闭包捕获（见函数末尾声明）
		rec.AssistantText = assistantText
		if err := p.history.Append(rec); err != nil {
			log.Printf("[pipeline] 写对话记录失败: %v", err)
		}
	}()

	// 1. ASR：上行 Opus → PCM → 文字（codec 为 noop 时透传）
	pcm, err := p.codec.DecodeToPCM(ctx, audioIn)
	if err != nil {
		return fmt.Errorf("音频解码: %w", err)
	}
	text, err := asr.Transcribe(ctx, pcm, 16000)
	if err != nil {
		return fmt.Errorf("语音识别: %w", err)
	}
	if text == "" {
		log.Printf("[pipeline] 会话 %s 识别为空，跳过", sess.SessionID)
		return nil
	}
	log.Printf("[pipeline] 会话 %s STT: %s", sess.SessionID, text)
	_ = p.sender.SendText(newSTTFrame(sess.SessionID, text)) // 显示字幕
	sess.AddMessage("user", text)
	userText = text // M3: 记录用户原话

	// 2. S2 插槽：读取说话人身份（M1/M2 为空，不影响行为）
	speakerID, _ = sess.GetSpeaker()

	// 3. 构造 LLM 请求：system prompt（含 speaker_id 分支）+ 历史 + 工具列表
	messages := buildMessages(sess, text, speakerID)
	req := capability.ChatRequest{
		Messages:  messages,
		Tools:     p.tools.Specs(),
		SpeakerID: speakerID,
	}
	stream, err := llm.Chat(ctx, req)
	if err != nil {
		return fmt.Errorf("LLM 调用: %w", err)
	}

	// 4. TTS 状态机：第一次文本时发 start，流结束发 stop
	sess.SetState(session.StateSpeaking)
	ttsStarted := false
	defer func() {
		if ttsStarted {
			_ = p.sender.SendText(newTTSFrame(sess.SessionID, "stop", ""))
		}
	}()

	for chunk := range stream {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if chunk.ToolCall != nil {
			// S3：工具调用 → 注册中心分发 → 结果作为 tool message
			argsJSON, _ := json.Marshal(chunk.ToolCall.Arguments)
			callRec := history.ToolCallRecord{Name: chunk.ToolCall.Name, Args: string(argsJSON)}
			res, err := p.tools.Call(ctx, chunk.ToolCall.Name, chunk.ToolCall.Arguments, sess)
			if err != nil {
				log.Printf("[pipeline] 工具 %s 调用失败: %v", chunk.ToolCall.Name, err)
				callRec.Error = err.Error()
				sess.AddMessage("tool", "工具调用失败："+err.Error())
			} else {
				callRec.Result = res.Content
				sess.AddMessage("tool", res.Content)
				// M3: 工具返回 play_url → 通过 mcp 帧下发，让设备播放拉流地址。
				if playURL, ok := res.Data["play_url"].(string); ok && playURL != "" {
					_ = p.sender.SendText(newPlayURLFrame(sess.SessionID, playURL, res.Data))
				}
			}
			toolCalls = append(toolCalls, callRec) // M3: 记录工具调用
			continue
		}
		if chunk.Text != "" {
			assistantText += chunk.Text
			if !ttsStarted {
				_ = p.sender.SendText(newTTSFrame(sess.SessionID, "start", ""))
				ttsStarted = true
			}
			// sentence_start：把当前句子显示到屏幕
			_ = p.sender.SendText(newTTSFrame(sess.SessionID, "sentence_start", chunk.Text))
			audioStream, err := tts.Synthesize(ctx, chunk.Text)
			if err != nil {
				log.Printf("[pipeline] TTS 失败: %v", err)
				continue
			}
			for opus := range audioStream {
				if ctx.Err() != nil {
					return ctx.Err()
				}
				// 下行 opus 由 TTS 服务直接产出；codec=http 时可在此转码
				_ = p.sender.SendAudio(opus)
			}
		}
	}
	if assistantText != "" {
		sess.AddMessage("assistant", assistantText)
	}
	sess.TrimHistory(p.memoryTurns)
	sess.SetState(session.StateIdle)
	return nil
}

// buildMessages 组装 system prompt + 历史 + 当前问题。
// speaker_id 为空时不注入身份句——单人场景行为与无插槽时完全一致。
func buildMessages(sess *session.Context, current, speakerID string) []capability.Message {
	sys := "你是小智，一个简洁友好的语音助手。回答尽量口语化、简短。"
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
