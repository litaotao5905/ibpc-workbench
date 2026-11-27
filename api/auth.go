package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"log"
	"net"
	"net/http"
	"regexp"
	"strings"
	"unicode/utf8"

	"ibpc-workbench/model"
	"ibpc-workbench/service"
)

const (
	oauthPurposeLogin = "login"
	oauthPurposeBind  = "bind"

	sessionCookieName = "ibpc_session"
	// codeLoginRequired 未登录。与个人飞书授权缺失的 40100 分开，避免前端把「去登录」当成「去授权个人令牌」。
	codeLoginRequired = 40101
)

type ctxUserKey struct{}

func withUser(ctx context.Context, u *model.WorkbenchUser) context.Context {
	return context.WithValue(ctx, ctxUserKey{}, u)
}

func userFrom(r *http.Request) *model.WorkbenchUser {
	if r == nil {
		return nil
	}
	u, _ := r.Context().Value(ctxUserKey{}).(*model.WorkbenchUser)
	return u
}

var openIDPattern = regexp.MustCompile(`^ou_[0-9a-fA-F]{16,64}$`)

func (h *Handler) authenticate(r *http.Request) (*model.WorkbenchUser, bool) {
	if c, err := r.Cookie(sessionCookieName); err == nil {
		if u := h.svc.SessionUser(c.Value); u != nil {
			return u, true
		}
	}
	if h.assumeUser != nil && model.ValidRole(h.assumeUser.Role) && h.assumeUser.OpenID != "" {
		cp := *h.assumeUser
		return &cp, true
	}
	return nil, false
}

func (h *Handler) loginRequired(w http.ResponseWriter) {
	w.Header().Set("Cache-Control", "no-store")
	h.json(w, http.StatusUnauthorized, map[string]interface{}{
		"code":       codeLoginRequired,
		"msg":        "未登录或登录已过期，请使用飞书账号登录",
		"need_login": true,
	})
}

func (h *Handler) requireAdmin(w http.ResponseWriter, r *http.Request) (*model.WorkbenchUser, bool) {
	u := userFrom(r)
	if !h.canManageProject(u) {
		h.error(w, http.StatusForbidden, "需要管理员权限")
		return nil, false
	}
	return u, true
}

func publicUser(u *model.WorkbenchUser) map[string]interface{} {
	if u == nil {
		return nil
	}
	return map[string]interface{}{
		"open_id":       u.OpenID,
		"name":          u.Name,
		"en_name":       u.EnName,
		"avatar_url":    u.AvatarURL,
		"email":         u.Email,
		"role":          u.Role,
		"created_at":    u.CreatedAt,
		"updated_at":    u.UpdatedAt,
		"last_login_at": u.LastLoginAt,
	}
}

func (h *Handler) sessionCookieSecure(r *http.Request) bool {
	if r != nil && r.TLS != nil {
		return true
	}
	if r != nil && strings.EqualFold(strings.TrimSpace(r.Header.Get("X-Forwarded-Proto")), "https") {
		return true
	}
	host := ""
	if r != nil {
		host = r.Host
		if h, _, err := net.SplitHostPort(host); err == nil {
			host = h
		}
	}
	switch strings.ToLower(host) {
	case "127.0.0.1", "localhost", "::1":
		return false
	}
	return strings.HasPrefix(strings.ToLower(h.oauthRedirectURI()), "https://")
}

func (h *Handler) setSessionCookie(w http.ResponseWriter, r *http.Request, sess *model.Session) {
	if sess == nil {
		return
	}
	c := &http.Cookie{
		Name:     sessionCookieName,
		Value:    sess.ID,
		Path:     "/",
		HttpOnly: true,
		SameSite: http.SameSiteLaxMode,
		Secure:   h.sessionCookieSecure(r),
		Expires:  sess.ExpiresAt,
		MaxAge:   int(sess.ExpiresAt.Sub(sess.CreatedAt).Seconds()),
	}
	http.SetCookie(w, c)
}

func (h *Handler) clearSessionCookie(w http.ResponseWriter, r *http.Request) {
	http.SetCookie(w, &http.Cookie{
		Name:     sessionCookieName,
		Value:    "",
		Path:     "/",
		HttpOnly: true,
		SameSite: http.SameSiteLaxMode,
		Secure:   h.sessionCookieSecure(r),
		MaxAge:   -1,
	})
}

func appCredsReady(appID, appSecret string) bool {
	appID = strings.TrimSpace(appID)
	appSecret = strings.TrimSpace(appSecret)
	if appID == "" || appSecret == "" {
		return false
	}
	return strings.Trim(strings.ToLower(appSecret), "x") != ""
}

func (h *Handler) handleAuthOptions(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		h.error(w, http.StatusMethodNotAllowed, "Method not allowed")
		return
	}
	snap := h.cfg.Snapshot()
	w.Header().Set("Cache-Control", "no-store")
	h.json(w, http.StatusOK, map[string]interface{}{
		"code": 0,
		"data": map[string]interface{}{
			"mock":               snap.Server.Mock && isLoopbackRequest(r),
			"oauth_redirect_uri": h.oauthRedirectURI(),
			"login_url":          "/api/auth/login",
			"app_id":             snap.Feishu.AppID,
		},
	})
}

func wantsJSON(r *http.Request) bool {
	if r.URL.Query().Get("format") == "json" {
		return true
	}
	accept := r.Header.Get("Accept")
	return strings.Contains(accept, "application/json") && !strings.Contains(accept, "text/html")
}

func (h *Handler) handleAuthLogin(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodPost {
		h.error(w, http.StatusMethodNotAllowed, "Method not allowed")
		return
	}
	snap := h.cfg.Snapshot()
	redirectURI := h.oauthRedirectURI()
	if !appCredsReady(snap.Feishu.AppID, snap.Feishu.AppSecret) {
		msg := "未配置飞书 app_id 或 app_secret，无法发起登录"
		if wantsJSON(r) {
			h.error(w, http.StatusBadRequest, msg)
			return
		}
		writeOAuthResultPage(w, http.StatusBadRequest, false, "无法登录", html.EscapeString(msg), "")
		return
	}
	authURL := h.svc.GenerateOAuthURL(redirectURI, h.issueOAuthState(oauthStateRecord{purpose: oauthPurposeLogin}))
	if wantsJSON(r) {
		h.json(w, http.StatusOK, map[string]interface{}{
			"code": 0,
			"data": map[string]interface{}{
				"url":          authURL,
				"redirect_uri": redirectURI,
			},
		})
		return
	}
	http.Redirect(w, r, authURL, http.StatusFound)
}

func isLoopbackRequest(r *http.Request) bool {
	isLoopback := func(host string) bool {
		ip := net.ParseIP(host)
		return ip.Equal(net.IPv4(127, 0, 0, 1)) || ip.Equal(net.IPv6loopback)
	}
	peer, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil || !isLoopback(peer) {
		return false
	}
	// Forwarded requests arriving through a local proxy must not inherit its loopback identity.
	for _, name := range []string{"Forwarded", "X-Forwarded-For", "X-Real-IP", "CF-Connecting-IP", "True-Client-IP"} {
		if len(r.Header.Values(name)) > 0 {
			return false
		}
	}
	host := r.Host
	if name, _, err := net.SplitHostPort(host); err == nil {
		host = name
	}
	host = strings.Trim(host, "[]")
	return strings.EqualFold(host, "localhost") || isLoopback(host)
}

func (h *Handler) handleMockLogin(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		h.error(w, http.StatusMethodNotAllowed, "Method not allowed")
		return
	}
	if !isLoopbackRequest(r) {
		h.error(w, http.StatusForbidden, "离线模拟登录仅限本机环回访问")
		return
	}
	user, sess, err := h.svc.MockLogin()
	if err != nil {
		status := http.StatusForbidden
		if !errors.Is(err, service.ErrMockLoginDisabled) {
			status = http.StatusInternalServerError
		}
		h.error(w, status, err.Error())
		return
	}
	h.setSessionCookie(w, r, sess)
	w.Header().Set("Cache-Control", "no-store")
	h.json(w, http.StatusOK, map[string]interface{}{
		"code": 0,
		"msg":  "已以种子管理员登录（离线模拟）",
		"data": publicUser(user),
	})
}

func (h *Handler) handleAuthMe(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		h.error(w, http.StatusMethodNotAllowed, "Method not allowed")
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	h.json(w, http.StatusOK, map[string]interface{}{
		"code": 0,
		"data": publicUser(userFrom(r)),
	})
}

func (h *Handler) handleAuthLogout(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		h.error(w, http.StatusMethodNotAllowed, "Method not allowed")
		return
	}
	if c, err := r.Cookie(sessionCookieName); err == nil {
		if err := h.svc.DeleteSession(c.Value); err != nil {
			h.error(w, http.StatusInternalServerError, "注销会话失败，请重试")
			return
		}
	}
	h.clearSessionCookie(w, r)
	h.json(w, http.StatusOK, map[string]interface{}{
		"code": 0,
		"msg":  "已退出登录",
	})
}

func (h *Handler) finishOAuthCallback(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	code := q.Get("code")
	if code == "" {
		errDesc := q.Get("error_description")
		if errDesc == "" {
			errDesc = q.Get("error")
		}
		if errDesc == "" {
			errDesc = "未能获取到有效的授权 code"
		}
		writeOAuthResultPage(w, http.StatusBadRequest, false, "飞书授权失败", html.EscapeString(errDesc), "")
		return
	}
	state, ok := h.consumeOAuthState(q.Get("state"))
	if !ok {
		writeOAuthResultPage(w, http.StatusBadRequest, false, "授权请求已失效",
			"state 校验未通过（可能已超时或服务已重启），请回到工作台重新发起授权。", "")
		return
	}
	redirectURI := h.oauthRedirectURI()
	switch state.purpose {
	case oauthPurposeLogin:
		h.finishLoginCallback(w, r, code, redirectURI)
	case oauthPurposeBind:
		h.finishBindCallback(w, r, code, redirectURI, state)
	default:
		writeOAuthResultPage(w, http.StatusBadRequest, false, "授权请求无效", "无法识别的授权用途。", "")
	}
}

func (h *Handler) finishLoginCallback(w http.ResponseWriter, r *http.Request, code, redirectURI string) {
	user, sess, err := h.svc.CompleteLogin(code, redirectURI)
	if err != nil {
		if errors.Is(err, model.ErrNotMember) {
			detail := "该飞书账号未开通或已被管理员移除。请管理员在「系统配置 → 成员管理」重新添加后再登录。"
			var denied *service.LoginDeniedError
			if errors.As(err, &denied) && denied.OpenID != "" {
				who := denied.Name
				if who == "" {
					who = "该用户"
				}
				detail = fmt.Sprintf("飞书账号 <b>%s</b>（<code>%s</code>）已被管理员移除或停用，如需恢复访问请联系管理员在系统配置中重新添加。",
					html.EscapeString(who), html.EscapeString(denied.OpenID))
			}
			writeOAuthResultPage(w, http.StatusForbidden, false, "暂无登录权限", detail, "")
			return
		}
		log.Printf("工作台登录失败: %v", err)
		writeOAuthResultPage(w, http.StatusInternalServerError, false, "登录失败", html.EscapeString(truncateRunes(err.Error(), maxErrorMsgRune)), "")
		return
	}
	h.setSessionCookie(w, r, sess)
	w.Header().Set("Cache-Control", "no-store")
	http.Redirect(w, r, "/", http.StatusFound)
	_ = user
}

func (h *Handler) finishBindCallback(w http.ResponseWriter, r *http.Request, code, redirectURI string, state oauthStateRecord) {
	user, ok := h.authenticate(r)
	if !ok || user.OpenID != state.openID {
		writeOAuthResultPage(w, http.StatusUnauthorized, false, "请先登录", "绑定个人身份前需要先登录工作台。", "")
		return
	}
	auth, bindErr := h.svc.BindOAuthCode(user.OpenID, code, redirectURI)
	if bindErr != nil {
		writeOAuthResultPage(w, http.StatusBadRequest, false, "绑定个人身份失败", html.EscapeString(truncateRunes(bindErr.Error(), maxErrorMsgRune)), "")
		return
	}
	authName := auth.Name
	if authName == "" {
		authName = user.Name
	}
	if authName == "" {
		authName = "开发者"
	}
	writeOAuthResultPage(w, http.StatusOK, true, "授权成功",
		fmt.Sprintf("已关联飞书用户 <b>%s</b>，正在返回工作台…", html.EscapeString(authName)), authName, state.origin)
}

type memberWriteReq struct {
	OpenID string `json:"open_id"`
	Name   string `json:"name"`
	Role   string `json:"role"`
}

func normalizeMemberName(name string) (string, error) {
	name = strings.TrimSpace(name)
	if utf8.RuneCountInString(name) > 64 {
		return "", fmt.Errorf("姓名过长")
	}
	return name, nil
}

func (h *Handler) handleAdminUsers(w http.ResponseWriter, r *http.Request) {
	if _, ok := h.requireAdmin(w, r); !ok {
		return
	}
	switch r.Method {
	case http.MethodGet:
		users := h.svc.ListWorkbenchUsers()
		out := make([]map[string]interface{}, 0, len(users))
		for _, u := range users {
			out = append(out, publicUser(u))
		}
		h.json(w, http.StatusOK, map[string]interface{}{
			"code": 0,
			"data": out,
		})
	case http.MethodPost:
		var req memberWriteReq
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			h.error(w, http.StatusBadRequest, "解析参数失败: "+err.Error())
			return
		}
		openID := strings.TrimSpace(req.OpenID)
		if !openIDPattern.MatchString(openID) {
			h.error(w, http.StatusBadRequest, "open_id 格式不正确，应为 ou_ 加十六进制")
			return
		}
		name, err := normalizeMemberName(req.Name)
		if err != nil {
			h.error(w, http.StatusBadRequest, err.Error())
			return
		}
		role := strings.TrimSpace(req.Role)
		if role == "" {
			role = model.RoleMember
		}
		if !model.ValidRole(role) {
			h.error(w, http.StatusBadRequest, "角色只能是 admin 或 member")
			return
		}
		user, err := h.svc.UpsertWorkbenchUser(openID, name, role)
		if err != nil {
			h.error(w, memberWriteStatus(err), err.Error())
			return
		}
		h.json(w, http.StatusOK, map[string]interface{}{
			"code": 0,
			"msg":  "成员已保存",
			"data": publicUser(user),
		})
	default:
		h.error(w, http.StatusMethodNotAllowed, "Method not allowed")
	}
}

func (h *Handler) handleAdminUserByID(w http.ResponseWriter, r *http.Request) {
	if _, ok := h.requireAdmin(w, r); !ok {
		return
	}
	openID := strings.TrimPrefix(r.URL.Path, "/api/admin/users/")
	openID = strings.Trim(openID, "/")
	if !openIDPattern.MatchString(openID) {
		h.error(w, http.StatusBadRequest, "open_id 格式不正确")
		return
	}
	switch r.Method {
	case http.MethodPut, http.MethodPatch, http.MethodPost:
		var req memberWriteReq
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			h.error(w, http.StatusBadRequest, "解析参数失败: "+err.Error())
			return
		}
		name, err := normalizeMemberName(req.Name)
		if err != nil {
			h.error(w, http.StatusBadRequest, err.Error())
			return
		}
		role := strings.TrimSpace(req.Role)
		if !model.ValidRole(role) {
			h.error(w, http.StatusBadRequest, "角色只能是 admin 或 member")
			return
		}
		user, err := h.svc.UpsertWorkbenchUser(openID, name, role)
		if err != nil {
			h.error(w, memberWriteStatus(err), err.Error())
			return
		}
		h.json(w, http.StatusOK, map[string]interface{}{
			"code": 0,
			"msg":  "成员已更新",
			"data": publicUser(user),
		})
	case http.MethodDelete:
		if err := h.svc.RemoveWorkbenchUser(openID); err != nil {
			h.error(w, memberWriteStatus(err), err.Error())
			return
		}
		h.json(w, http.StatusOK, map[string]interface{}{
			"code": 0,
			"msg":  "成员已移除",
		})
	default:
		h.error(w, http.StatusMethodNotAllowed, "Method not allowed")
	}
}

func memberWriteStatus(err error) int {
	switch {
	case errors.Is(err, model.ErrNotMember):
		return http.StatusForbidden
	case errors.Is(err, model.ErrSeedProtected), errors.Is(err, model.ErrLastAdmin), errors.Is(err, model.ErrObsoleteAdmin):
		return http.StatusBadRequest
	default:
		if err != nil && strings.Contains(err.Error(), "不存在") {
			return http.StatusNotFound
		}
		return http.StatusBadRequest
	}
}

func isPublicAsset(path string) bool {
	switch path {
	case "/login", "/login.html",
		// The sandboxed Word frame cannot send the session cookie for its static scripts.
		"/file-preview-word.js", "/vendor/jszip.min.js", "/vendor/docx-preview.min.js",
		"/brand-workbench.png",
		"/favicon-workbench.png",
		"/apple-touch-icon.png",
		"/manifest.webmanifest",
		"/icons/icon-32.png",
		"/icons/icon-64.png",
		"/icons/icon-128.png",
		"/icons/icon-180.png",
		"/icons/icon-192.png",
		"/icons/icon-512.png",
		"/icons/icon-1024.png":
		return true
	default:
		return false
	}
}

// isPagePath 控制台文档路径。带扩展名的静态资源未登录时返回 401，避免把登录页当成脚本。
func isPagePath(path string) bool {
	switch path {
	case "/", "/index.html":
		return true
	}
	base := path
	if i := strings.LastIndex(base, "/"); i >= 0 {
		base = base[i+1:]
	}
	return base == "" || !strings.Contains(base, ".")
}

func wantsHTML(r *http.Request) bool {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		return false
	}
	accept := r.Header.Get("Accept")
	if strings.TrimSpace(accept) == "" {
		return true
	}
	return strings.Contains(accept, "text/html") || strings.Contains(accept, "application/xhtml")
}

// ProtectStatic 未登录时只放行登录页、百胜中国图标和 Web App Manifest；其余页面跳到 /login，脚本与接口资源返回 401。
func (h *Handler) ProtectStatic(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		path := r.URL.Path
		if path == "/login" {
			path = "/login.html"
			r = r.Clone(r.Context())
			u := *r.URL
			u.Path = "/login.html"
			r.URL = &u
		}
		_, loggedIn := h.authenticate(r)
		if loggedIn && (path == "/login.html") {
			http.Redirect(w, r, "/", http.StatusFound)
			return
		}
		if isPublicAsset(path) || path == "/login.html" {
			next.ServeHTTP(w, r)
			return
		}
		if !loggedIn {
			if wantsHTML(r) && isPagePath(path) {
				http.Redirect(w, r, "/login", http.StatusFound)
				return
			}
			h.loginRequired(w)
			return
		}
		next.ServeHTTP(w, r)
	})
}
