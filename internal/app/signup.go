package app

// 用户自助注册：受 SecurityConfig.AllowSignup 开关控制（默认关闭，仅管理员可建号）。
// 开启后任何访客可注册为「普通用户」，账号数据与其他账号隔离。

import (
	"net/http"
	"strings"
	"time"
)

func (a *App) handleSignup(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeErr(w, 405, "method not allowed")
		return
	}
	var body struct {
		Username string `json:"username"`
		Password string `json:"password"`
	}
	if err := decodeJSONBody(r, &body, 1<<16); err != nil {
		writeErr(w, 400, "请求格式错误")
		return
	}
	username := strings.TrimSpace(body.Username)
	if !validAuthUsername(username) {
		writeErr(w, 400, "用户名不合法，不能包含空白、控制字符或 |")
		return
	}
	if len(body.Password) < 4 || len(body.Password) > 128 {
		writeErr(w, 400, "密码长度需为 4-128 位")
		return
	}
	salt := randomHex(16)
	hash := hashPassword(body.Password, salt, 40000)
	exists, allowed, applied := false, false, false
	updated := a.db.UpdateSecurity(func(c *SecurityConfig) {
		if !securityHasUsers(*c) {
			// 尚未初始化时不允许注册，必须先由管理员完成首次设置。
			return
		}
		if !c.AllowSignup {
			return
		}
		allowed = true
		if _, found := c.Users[username]; found {
			exists = true
			return
		}
		if c.Users == nil {
			c.Users = map[string]*UserAccount{}
		}
		applied = true
		now := time.Now().Format(time.RFC3339)
		c.Users[username] = &UserAccount{
			Username: username, Salt: salt, PasswordHash: hash, Role: UserRoleUser,
			TokenVersion: randomHex(8), CreatedAt: now, UpdatedAt: now,
		}
	})
	if !allowed {
		writeErr(w, 403, "管理员未开启自助注册")
		return
	}
	if exists {
		writeErr(w, 409, "用户名已存在")
		return
	}
	if !applied {
		writeErr(w, 500, "注册失败")
		return
	}
	if !a.checkSecurityPersistence(w) {
		return
	}
	_ = updated
	writeJSON(w, 200, map[string]any{"ok": true, "username": username, "role": UserRoleUser})
}
