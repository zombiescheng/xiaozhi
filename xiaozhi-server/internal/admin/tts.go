package admin

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/local/xiaozhi-server/internal/config"
)

// ttsBaseURL 从 capabilities.tts.url 推出 TTS 服务根地址。
// 例如 http://127.0.0.1:8002/tts/stream → http://127.0.0.1:8002
func (s *Server) ttsBaseURL() string {
	u := s.cfg.Capabilities.TTS.URL
	if u == "" {
		u = "http://127.0.0.1:8002/tts/stream"
	}
	parsed, err := url.Parse(u)
	if err != nil {
		return "http://127.0.0.1:8002"
	}
	return fmt.Sprintf("%s://%s", parsed.Scheme, parsed.Host)
}

// ttsCall 调 Python TTS 控制接口，返回解析后的 JSON。
func (s *Server) ttsCall(method, path string, body any) (map[string]any, error) {
	var reader io.Reader
	if body != nil {
		b, _ := json.Marshal(body)
		reader = bytes.NewReader(b)
	}
	req, err := http.NewRequest(method, s.ttsBaseURL()+path, reader)
	if err != nil {
		return nil, err
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	client := &http.Client{Timeout: 20 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("调用 TTS 服务失败: %w", err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	var out map[string]any
	if err := json.Unmarshal(raw, &out); err != nil {
		return nil, fmt.Errorf("TTS 服务响应解析失败: %v (%s)", err, string(raw))
	}
	if resp.StatusCode >= 400 {
		if e, ok := out["error"].(string); ok {
			return out, fmt.Errorf("%s", e)
		}
		return out, fmt.Errorf("TTS 服务返回 %d", resp.StatusCode)
	}
	return out, nil
}

// ttsInfo 返回可用引擎列表 + 当前状态。
func (s *Server) ttsInfo(w http.ResponseWriter, r *http.Request) {
	engines, err := s.ttsCall(http.MethodGet, "/engines", nil)
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err != nil {
		writeJSON(w, map[string]any{
			"ok": false, "error": err.Error(),
			"engines": []any{}, "active": "",
			"configured_engine": s.cfg.Capabilities.TTS.EngineName(),
		})
		return
	}
	out := map[string]any{
		"ok":                true,
		"engines":           engines["engines"],
		"active":            engines["active"],
		"configured_engine": s.cfg.Capabilities.TTS.EngineName(),
		"voice":             s.cfg.Capabilities.TTS.Voice,
	}
	writeJSON(w, out)
}

type ttsActivateReq struct {
	Engine string `json:"engine"`
	Voice  string `json:"voice"`
}

// ttsActivate 运行时切换引擎/模型：先落盘配置，再调 Python 切换；失败时不动配置。
func (s *Server) ttsActivate(w http.ResponseWriter, r *http.Request) {
	var req ttsActivateReq
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSON(w, map[string]any{"ok": false, "error": "请求格式错误: " + err.Error()})
		return
	}
	req.Engine = strings.TrimSpace(req.Engine)
	if req.Engine == "" {
		writeJSON(w, map[string]any{"ok": false, "error": "请选择引擎"})
		return
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	// 先调 Python 切换（它会校验引擎是否存在并触发预热）；成功后才落盘。
	res, err := s.ttsCall(http.MethodPost, "/engine/activate", map[string]any{"engine": req.Engine})
	if err != nil {
		writeJSON(w, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	voice := strings.TrimSpace(req.Voice)
	if voice == "" {
		voice = s.cfg.Capabilities.TTS.Voice
	}
	if err := config.UpdateTTS(s.cfgPath, req.Engine, voice); err != nil {
		writeJSON(w, map[string]any{"ok": false, "error": "保存配置失败: " + err.Error()})
		return
	}
	s.cfg.Capabilities.TTS.Engine = req.Engine
	s.cfg.Capabilities.TTS.Voice = voice
	writeJSON(w, map[string]any{
		"ok": true, "engine": req.Engine, "active": res["active"],
		"message": fmt.Sprintf("已切换到 %s（预热在后台进行，下一句生效）", req.Engine),
	})
}

type ttsPreviewReq struct {
	Engine string `json:"engine"`
	Text   string `json:"text"`
}

// ttsPreview 用指定引擎合成试听文本，直接返回 Opus 帧数组给前端播放。
func (s *Server) ttsPreview(w http.ResponseWriter, r *http.Request) {
	var req ttsPreviewReq
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSON(w, map[string]any{"ok": false, "error": "请求格式错误: " + err.Error()})
		return
	}
	if strings.TrimSpace(req.Text) == "" {
		req.Text = "你好，我是小智"
	}
	body := map[string]any{"text": req.Text}
	if e := strings.TrimSpace(req.Engine); e != "" {
		body["engine"] = e
	}
	res, err := s.ttsCall(http.MethodPost, "/engine/preview", body)
	if err != nil {
		writeJSON(w, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	writeJSON(w, res)
}
