package protocol

import (
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"time"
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
	websocketURL string
	otaPath      string
}

func NewOTAHandler(websocketURL, otaPath string) *OTAHandler {
	return &OTAHandler{websocketURL: websocketURL, otaPath: otaPath}
}

func (h *OTAHandler) Register(mux *http.ServeMux) {
	mux.HandleFunc(h.otaPath, h.handle)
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

	resp := map[string]any{
		"websocket": map[string]any{
			"url":   h.websocketURL,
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
