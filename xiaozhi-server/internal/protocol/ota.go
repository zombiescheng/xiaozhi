package protocol

import (
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"strings"
	"time"

	"github.com/local/xiaozhi-server/internal/advertise"
)

// OTA 引导接口。
//
// 关键认知（已按官方 docs/ota.md 核实）：
//   设备开机第一个请求就是 OTA——通过响应里的 websocket.url 才知道连谁。
//   不实现 OTA，设备根本连不上后台。固件分发（bin）M1 不做，但配置下发必须做。
//   三条铁律：
//     1. 不返回 mqtt 字段 → 设备走 WebSocket（返回哪怕空 mqtt 都会优先走 MQTT）；
//     2. firmware.url 留空 → 不触发固件升级；
//     3. 不返回 activation → 设备视为已绑定，跳过激活流程。
type OTAHandler struct {
	websocketURL string // 固定 WS 地址（auto 推导失败时的回退值）
	otaPath      string
	wsPath       string
	autoAddress  bool // 是否按请求来源自动推导 WS 地址
}

// NewOTAHandler 构造 OTA handler。
// autoAddress=true 时优先用设备请求的 Host 生成 WS 地址（内外网自适应），
// 推导失败（如 Host 为回环地址）才回退到 websocketURL。
func NewOTAHandler(websocketURL, otaPath, wsPath string, autoAddress bool) *OTAHandler {
	return &OTAHandler{websocketURL: websocketURL, otaPath: otaPath, wsPath: wsPath, autoAddress: autoAddress}
}

// urlFor 返回本次请求应下发给设备的 WS 地址。
func (h *OTAHandler) urlFor(r *http.Request) string {
	if h.autoAddress {
		if url := advertise.WSURL(advertise.BaseFromRequest(r), h.wsPath); url != "" {
			return url
		}
	}
	return h.websocketURL
}

func (h *OTAHandler) Register(mux *http.ServeMux) {
	mux.HandleFunc(h.otaPath, h.handle)
	// 兼容配网时手填不带尾斜杠的地址（如 http://IP:8000/xiaozhi/ota）。
	// 否则 ServeMux 会 307 重定向到带斜杠路径，而 ESP32 OTA 客户端不跟随重定向，
	// 设备会一直重复报到失败。
	if trimmed := strings.TrimRight(h.otaPath, "/"); trimmed != "" && trimmed != h.otaPath {
		mux.HandleFunc(trimmed, h.handle)
	}
}

func (h *OTAHandler) handle(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodGet {
		fmt.Fprint(w, "小智 OTA 接口运行正常（自建后台）")
		return
	}
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}

	// 记录设备上报信息（Device-Id / Client-Id / User-Agent / version 等）。
	// 服务端只需读取关心的字段，其余忽略。
	deviceID := r.Header.Get("Device-Id")
	clientID := r.Header.Get("Client-Id")
	ua := r.Header.Get("User-Agent")
	log.Printf("[ota] 设备报到 device=%s client=%s ua=%s", deviceID, clientID, ua)

	// 尽量解析请求体中的版本/板型用于日志，失败不影响配置下发。
	var req struct {
		Version     int    `json:"version"`
		Application struct {
			Version string `json:"version"`
		} `json:"application"`
		Board string `json:"board"`
	}
	_ = json.NewDecoder(r.Body).Decode(&req)
	log.Printf("[ota] 固件版本=%s 板型=%s 协议版本=%d", req.Application.Version, req.Board, req.Version)

	wsURL := h.urlFor(r)
	log.Printf("[ota] 下发 websocket.url=%s (auto=%v, host=%s)", wsURL, h.autoAddress, r.Host)

	resp := map[string]any{
		"websocket": map[string]any{
			"url":   wsURL,
			"token": "",
		},
		"server_time": map[string]any{
			"timestamp":       time.Now().UnixMilli(),
			"timezone_offset": 480, // UTC+8
		},
		"firmware": map[string]any{
			"version": "0.0.1",
			"url":     "", // 空 = 不升级
		},
		// 刻意不返回 mqtt、activation
	}
	w.Header().Set("Content-Type", "application/json")
	if err := json.NewEncoder(w).Encode(resp); err != nil {
		log.Printf("[ota] 写响应失败: %v", err)
	}
}
