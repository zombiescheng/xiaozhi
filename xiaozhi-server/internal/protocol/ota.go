package protocol

import (
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"strings"
	"time"

	"github.com/local/xiaozhi-server/internal/activation"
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
	autoAddress  bool                // 是否按请求来源自动推导 WS 地址
	activation   *activation.Manager // 设备绑定状态机；nil 表示不做激活（全部放行）
	timeoutMS    int                 // activation.timeout_ms，默认 3000
}

// SetActivation 注入设备绑定状态机并开启激活流程。
// 未调用时保持旧行为：不下发 activation，所有设备免绑定直连（向后兼容）。
func (h *OTAHandler) SetActivation(m *activation.Manager, timeoutMS int) *OTAHandler {
	h.activation = m
	if timeoutMS <= 0 {
		timeoutMS = 3000
	}
	h.timeoutMS = timeoutMS
	return h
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
	// 官方激活轮询端点：OTA 地址 + "activate"，如 /xiaozhi/ota/activate。
	// 设备报到拿到验证码后持续 POST 此端点：202=待绑定，200=绑定成功。
	activatePath := strings.TrimRight(h.otaPath, "/") + "/activate"
	mux.HandleFunc(activatePath, h.handleActivate)
	// 兼容配网时手填不带尾斜杠的地址（如 http://IP:8000/xiaozhi/ota）。
	// 否则 ServeMux 会 307 重定向到带斜杠路径，而 ESP32 OTA 客户端不跟随重定向，
	// 设备会一直重复报到失败。
	if trimmed := strings.TrimRight(h.otaPath, "/"); trimmed != "" && trimmed != h.otaPath {
		mux.HandleFunc(trimmed, h.handle)
	}
}

// handleActivate 官方激活轮询端点（v1：body 为 {}，无 HMAC 证明）。
// 服务端只看设备的绑定状态：已绑定 200，未绑定 202。
func (h *OTAHandler) handleActivate(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	// 未开启激活流程：一律视为已绑定，直接 200（向后兼容）。
	if h.activation == nil {
		writeActivateJSON(w, http.StatusOK, map[string]any{"message": "Device activated", "device_id": 0})
		return
	}
	deviceID := strings.TrimSpace(r.Header.Get("Device-Id"))
	if h.activation.IsBound(deviceID) {
		// device_id 官方返回服务记录 ID；自建单管理员模式用设备 MAC 标识。
		writeActivateJSON(w, http.StatusOK, map[string]any{"message": "Device activated", "device_id": deviceID})
		return
	}
	writeActivateJSON(w, http.StatusAccepted, map[string]any{"message": "Device activation timeout"})
}

func writeActivateJSON(w http.ResponseWriter, code int, v any) {
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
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
		Version     int `json:"version"`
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
		// 刻意不返回 mqtt
	}

	// 激活流程：仅当注入了状态机且设备未绑定时下发 activation。
	// 设备据此显示 + 语音播报验证码，用户到管理台完成绑定。
	if h.activation != nil {
		rep := activation.Report{
			DeviceID:   deviceID,
			ClientID:   clientID,
			UA:         ua,
			Board:      req.Board,
			AppVersion: req.Application.Version,
		}
		code, challenge, err := h.activation.EnsurePending(rep)
		if err != nil {
			log.Printf("[ota] 激活登记失败（不影响下发配置）: %v", err)
		} else if code != "" {
			resp["activation"] = map[string]any{
				"message":    h.activation.Message(),
				"code":       code,
				"challenge":  challenge,
				"timeout_ms": h.timeoutMS,
			}
			log.Printf("[ota] 设备未绑定，下发验证码 device=%s code=%s", deviceID, code)
		}
	}
	w.Header().Set("Content-Type", "application/json")
	if err := json.NewEncoder(w).Encode(resp); err != nil {
		log.Printf("[ota] 写响应失败: %v", err)
	}
}
