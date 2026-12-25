package app

import (
	"context"
	"net/http"
	"sort"
	"strings"
	"time"
)

type authPrincipalCtxKey struct{}

func withAuthPrincipal(r *http.Request, p authPrincipal) *http.Request {
	return r.WithContext(context.WithValue(r.Context(), authPrincipalCtxKey{}, p))
}

func (a *App) requestPrincipal(r *http.Request) (authPrincipal, bool) {
	if r != nil {
		if v := r.Context().Value(authPrincipalCtxKey{}); v != nil {
			if p, ok := v.(authPrincipal); ok {
				return p, true
			}
		}
	}
	if a == nil || a.db == nil || r == nil {
		return authPrincipal{}, false
	}
	return authPrincipalWithSecurity(a.db.GetSecurity(), r)
}

func (a *App) scopedDeviceID(r *http.Request, requested string) string {
	if p, ok := a.requestPrincipal(r); ok && p.Username != "" && a.authEnabled() {
		return userSyncDeviceID(p.Username)
	}
	if s := sanitizeDevice(requested); s != "" {
		return s
	}
	return deviceID(r)
}

func (a *App) scopedDeviceIDFromBody(r *http.Request, bodyDev string) string {
	if p, ok := a.requestPrincipal(r); ok && p.Username != "" && a.authEnabled() {
		return userSyncDeviceID(p.Username)
	}
	return sanitizeDevice(bodyDev)
}

func (a *App) scopedQueryDeviceID(r *http.Request) string {
	if p, ok := a.requestPrincipal(r); ok && p.Username != "" && a.authEnabled() {
		return userSyncDeviceID(p.Username)
	}
	return sanitizeDevice(r.URL.Query().Get("deviceId"))
}

func (a *App) requesterIsAdmin(r *http.Request) bool {
	if !a.authEnabled() {
		return true
	}
	p, ok := a.requestPrincipal(r)
	return ok && p.IsAdmin
}

func (a *App) quarkUsername(r *http.Request) string {
	if p, ok := a.requestPrincipal(r); ok && a.authEnabled() && p.Username != "" {
		return p.Username
	}
	return "local"
}

func adminOnlyAPI(r *http.Request) bool {
	p, m := r.URL.Path, r.Method
	for _, prefix := range []string{
		"/api/security", "/api/users", "/api/sites", "/api/skills", "/api/xptx",
		"/api/tasks", "/api/logs", "/api/backup", "/api/restore", "/api/downloads",
		"/api/cache", "/api/dns", "/api/notify", "/api/monitor", "/api/metrics",
		"/metrics", "/api/auth/token", "/api/import/tvbox", "/api/export/tvbox",
	} {
		if strings.HasPrefix(p, prefix) {
			return true
		}
	}
	switch p {
	case "/api/meta/config", "/api/meta/enrich", "/api/ai/config", "/api/ai/test", "/api/ai/usage", "/api/live/epg/refresh":
		return true
	case "/api/features", "/api/playback/config", "/api/home/config":
		return m != http.MethodGet
	}
	return false
}

func countEnabledAdmins(sec *SecurityConfig) int {
	n := 0
	for _, u := range sec.Users {
		if u != nil && u.Role == UserRoleAdmin && !u.Disabled && u.PasswordHash != "" {
			n++
		}
	}
	return n
}

func userAccountView(u *UserAccount) map[string]any {
	if u == nil {
		return nil
	}
	return map[string]any{
		"username":     u.Username,
		"role":         u.Role,
		"isAdmin":      u.Role == UserRoleAdmin,
		"disabled":     u.Disabled,
		"createdAt":    u.CreatedAt,
		"updatedAt":    u.UpdatedAt,
		"maxRating":    u.MaxRating,
		"parentalLock": u.ParentalLock,
		"maxContentRating": u.MaxContentRating,
	}
}

func (a *App) usersListView(sec SecurityConfig) map[string]any {
	names := make([]string, 0, len(sec.Users))
	for name := range sec.Users {
		names = append(names, name)
	}
	sort.Strings(names)
	items := make([]map[string]any, 0, len(names))
	for _, name := range names {
		items = append(items, userAccountView(sec.Users[name]))
	}
	return map[string]any{"ok": true, "items": items, "count": len(items)}
}

func (a *App) handleUsers(w http.ResponseWriter, r *http.Request) {
	principal, ok := a.requestPrincipal(r)
	if !ok {
		writeErr(w, 401, "请先登录")
		return
	}
	if !principal.IsAdmin {
		writeErr(w, 403, "需要管理员权限")
		return
	}
	switch r.Method {
	case http.MethodGet:
		writeJSON(w, 200, a.usersListView(a.db.GetSecurity()))
	case http.MethodPost:
		var body struct {
			Username string `json:"username"`
			Password string `json:"password"`
			Role     string `json:"role"`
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
		role := strings.TrimSpace(body.Role)
		if role == "" {
			role = UserRoleUser
		}
		if role != UserRoleAdmin && role != UserRoleUser {
			writeErr(w, 400, "角色只能是管理员或普通用户")
			return
		}
		salt := randomHex(16)
		hash := hashPassword(body.Password, salt, 40000)
		exists, applied := false, false
		updated := a.db.UpdateSecurity(func(c *SecurityConfig) {
			if !isAdminWithSecurity(*c, r) {
				return
			}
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
				Username: username, Salt: salt, PasswordHash: hash, Role: role,
				TokenVersion: randomHex(8), CreatedAt: now, UpdatedAt: now,
			}
		})
		if exists {
			writeErr(w, 409, "用户名已存在")
			return
		}
		if !applied {
			writeErr(w, 403, "需要管理员权限")
			return
		}
		if !a.checkSecurityPersistence(w) {
			return
		}
		res := a.usersListView(updated)
		res["created"] = username
		writeJSON(w, 200, res)
	default:
		writeErr(w, 405, "不支持的方法")
	}
}

func (a *App) handleUserAccount(w http.ResponseWriter, r *http.Request) {
	principal, ok := a.requestPrincipal(r)
	if !ok {
		writeErr(w, 401, "请先登录")
		return
	}
	if !principal.IsAdmin {
		writeErr(w, 403, "需要管理员权限")
		return
	}
	username := strings.TrimSpace(r.PathValue("username"))
	if !validAuthUsername(username) {
		writeErr(w, 400, "用户名不合法")
		return
	}
	switch r.Method {
	case http.MethodPost:
		var body struct {
			Role             string   `json:"role"`
			Disabled         *bool    `json:"disabled"`
			Password         string   `json:"password"`
			MaxRating        *float64 `json:"maxRating"`
			ParentalLock     *bool    `json:"parentalLock"`
			MaxContentRating *string  `json:"maxContentRating"`
		}
		if err := decodeJSONBody(r, &body, 1<<16); err != nil {
			writeErr(w, 400, "请求格式错误")
			return
		}
		if body.Role != "" && body.Role != UserRoleAdmin && body.Role != UserRoleUser {
			writeErr(w, 400, "角色只能是管理员或普通用户")
			return
		}
		if body.MaxRating != nil && (*body.MaxRating < 0 || *body.MaxRating > 10) {
			writeErr(w, 400, "评分上限需为 0-10（0 表示不限制）")
			return
		}
		if body.Password != "" && (len(body.Password) < 4 || len(body.Password) > 128) {
			writeErr(w, 400, "密码长度需为 4-128 位")
			return
		}
		if username == principal.Username && body.Password != "" {
			writeErr(w, 400, "请在右上角账号菜单修改自己的密码")
			return
		}
		if username == principal.Username && body.Disabled != nil && *body.Disabled {
			writeErr(w, 400, "不能停用当前登录账号")
			return
		}
		if username == principal.Username && body.Role != "" && body.Role != principal.Role {
			writeErr(w, 400, "不能修改当前登录账号的角色")
			return
		}
		var newSalt, newHash string
		if body.Password != "" {
			newSalt = randomHex(16)
			newHash = hashPassword(body.Password, newSalt, 40000)
		}
		notFound, lastAdmin, applied := false, false, false
		updated := a.db.UpdateSecurity(func(c *SecurityConfig) {
			if !isAdminWithSecurity(*c, r) {
				return
			}
			target := c.Users[username]
			if target == nil {
				notFound = true
				return
			}
			newRole := target.Role
			if body.Role != "" {
				newRole = body.Role
			}
			newDisabled := target.Disabled
			if body.Disabled != nil {
				newDisabled = *body.Disabled
			}
			wasEnabledAdmin := target.Role == UserRoleAdmin && !target.Disabled
			willBeEnabledAdmin := newRole == UserRoleAdmin && !newDisabled
			if wasEnabledAdmin && !willBeEnabledAdmin && countEnabledAdmins(c) <= 1 {
				lastAdmin = true
				return
			}
			applied = true
			now := time.Now().Format(time.RFC3339)
			wasDisabled := target.Disabled
			target.Role = newRole
			target.Disabled = newDisabled
			if newHash != "" {
				target.Salt = newSalt
				target.PasswordHash = newHash
				target.TokenVersion = randomHex(8)
			} else if newDisabled && !wasDisabled {
				target.TokenVersion = randomHex(8)
			}
			if body.MaxRating != nil {
				target.MaxRating = *body.MaxRating
			}
			if body.ParentalLock != nil {
				target.ParentalLock = *body.ParentalLock
			}
			if body.MaxContentRating != nil {
				target.MaxContentRating = strings.TrimSpace(*body.MaxContentRating)
			}
			target.UpdatedAt = now
			if c.Username == target.Username {
				c.Salt = target.Salt
				c.PasswordHash = target.PasswordHash
			}
		})
		if notFound {
			writeErr(w, 404, "用户不存在")
			return
		}
		if lastAdmin {
			writeErr(w, 400, "至少需要保留一个可用的管理员账号")
			return
		}
		if !applied {
			writeErr(w, 403, "需要管理员权限")
			return
		}
		if !a.checkSecurityPersistence(w) {
			return
		}
		res := a.usersListView(updated)
		res["user"] = userAccountView(updated.Users[username])
		writeJSON(w, 200, res)
	case http.MethodDelete:
		if username == principal.Username {
			writeErr(w, 400, "不能删除当前登录账号")
			return
		}
		notFound, lastAdmin, applied := false, false, false
		updated := a.db.UpdateSecurity(func(c *SecurityConfig) {
			if !isAdminWithSecurity(*c, r) {
				return
			}
			target := c.Users[username]
			if target == nil {
				notFound = true
				return
			}
			if target.Role == UserRoleAdmin && !target.Disabled && countEnabledAdmins(c) <= 1 {
				lastAdmin = true
				return
			}
			delete(c.Users, username)
			applied = true
		})
		if notFound {
			writeErr(w, 404, "用户不存在")
			return
		}
		if lastAdmin {
			writeErr(w, 400, "至少需要保留一个可用的管理员账号")
			return
		}
		if !applied {
			writeErr(w, 403, "需要管理员权限")
			return
		}
		a.db.PurgeDeviceData(userSyncDeviceID(username))
		a.removeQuarkState(username)
		if !a.checkSecurityPersistence(w) {
			return
		}
		writeJSON(w, 200, a.usersListView(updated))
	default:
		writeErr(w, 405, "不支持的方法")
	}
}
