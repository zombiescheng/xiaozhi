package admin

import (
	"context"
	"net/http"

	"github.com/local/xiaozhi-server/internal/user"
)

// 当前登录用户通过 request context 传给所有 handler，避免全局状态与并发串号。
type userContextKey struct{}

func contextWithUser(r *http.Request, u user.User) context.Context {
	return context.WithValue(r.Context(), userContextKey{}, u)
}

func userFromContext(r *http.Request) (user.User, bool) {
	u, ok := r.Context().Value(userContextKey{}).(user.User)
	return u, ok
}
