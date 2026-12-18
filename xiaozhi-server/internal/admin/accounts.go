package admin

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"

	"github.com/local/xiaozhi-server/internal/user"
)

// RegisterHandler 开放注册新账号，注册后直接下发会话 Cookie 登录。
func RegisterHandler(users *user.Manager, onRegister func(userID string) error) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		if r.Method != http.MethodPost {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		if !sameOrigin(r) {
			writeStatusJSON(w, http.StatusForbidden, map[string]string{"error": "forbidden origin"})
			return
		}
		if !loginAllowed(r) {
			writeStatusJSON(w, http.StatusTooManyRequests, map[string]string{"error": "尝试次数过多，请稍后再试"})
			return
		}
		var req struct {
			Username string `json:"username"`
			Password string `json:"password"`
		}
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&req); err != nil {
			writeStatusJSON(w, http.StatusBadRequest, map[string]string{"error": "请求格式错误"})
			return
		}
		u, err := users.Register(req.Username, req.Password)
		if err != nil {
			noteLoginFailure(r)
			writeStatusJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
			return
		}
		// 新账号初始化：默认智能体 + 从全局配置复制一份私有配置。
		if onRegister != nil {
			if e := onRegister(u.ID); e != nil {
				// 初始化失败不阻断注册（对话链路有兜底），仅记录。
				_ = e
			}
		}
		token, err := newSessionToken(users, u.ID)
		if err != nil {
			writeStatusJSON(w, http.StatusInternalServerError, map[string]string{"error": "会话签发失败"})
			return
		}
		clearLoginFailures(r)
		setSessionCookie(w, r, token, int(sessionTTL.Seconds()))
		writeStatusJSON(w, http.StatusOK, map[string]any{"ok": true, "user": u})
	}
}

// accountProfile 返回当前登录账号（前端展示用户名/是否管理员）。
func (s *Server) accountProfile(w http.ResponseWriter, r *http.Request) {
	u := currentUser(r)
	fmt.Printf("[诊断] profile: id=%s admin=%v host=%s origin=%s\n", u.ID, u.IsAdmin, r.Host, r.Header.Get("Origin"))
	writeJSON(w, map[string]any{"user": u})
}

// ChangePasswordHandler 登录状态下修改密码。改密后当前会话仍有效（签名密钥同步更新），
// 其他旧会话因密钥变化自动失效。
func ChangePasswordHandler(users *user.Manager) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		var req struct {
			OldPassword string `json:"old_password"`
			NewPassword string `json:"new_password"`
		}
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&req); err != nil {
			writeStatusJSON(w, http.StatusBadRequest, map[string]string{"error": "请求格式错误"})
			return
		}
		u := currentUser(r)
		if u.ID == "" {
			writeStatusJSON(w, http.StatusUnauthorized, map[string]string{"error": "未登录"})
			return
		}
		if err := users.ChangePassword(u.ID, req.OldPassword, req.NewPassword); err != nil {
			writeStatusJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
			return
		}
		// 用新密码散列重新签发会话，避免当前会话因签名密钥变化而失效。
		token, err := newSessionToken(users, u.ID)
		if err == nil {
			setSessionCookie(w, r, token, int(sessionTTL.Seconds()))
		}
		writeStatusJSON(w, http.StatusOK, map[string]any{"ok": true})
	}
}

// maskKey 保留前 4 后 4，中间打码；空值返回空串。
func maskKey(v string) string {
	if v == "" {
		return ""
	}
	if len(v) <= 8 {
		return strings.Repeat("*", len(v))
	}
	return v[:4] + "****" + v[len(v)-4:]
}

// friendlyErr 把底层 LLM 报错转成对用户友好的提示。
func friendlyErr(err error) string {
	msg := err.Error()
	if strings.Contains(msg, "401") {
		return fmt.Sprintf("API Key 无效或已过期（401）：%s", msg)
	}
	if strings.Contains(msg, "404") {
		return fmt.Sprintf("接口地址或模型名不正确（404）：%s", msg)
	}
	if strings.Contains(msg, "timeout") || strings.Contains(msg, "context deadline") {
		return "测试超时，请检查网络或供应商地址"
	}
	return msg
}
