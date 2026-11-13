package api

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"io"
	"log"
	"mime"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"sync"
	"time"

	"ibpc-workbench/config"
	"ibpc-workbench/feishu"
	"ibpc-workbench/model"
	"ibpc-workbench/service"
	"ibpc-workbench/storage"
)

type Handler struct {
	cfg     *config.AppConfig
	svc     *service.WorkbenchService
	project *model.Project

	// oauthStates 记录已签发的 OAuth state（防 CSRF），值为 oauthStateRecord
	oauthStates sync.Map

	// assumeUser 仅测试使用：非空时，没有会话 cookie 的请求视为该用户已登录。
	assumeUser *model.WorkbenchUser
}

// oauthStateRecord 区分工作台登录与个人令牌绑定，二者共用 /api/feishu/oauth/callback。
type oauthStateRecord struct {
	purpose   string
	origin    string
	openID    string
	expiresAt time.Time
}

const oauthStateTTL = 10 * time.Minute

// oauthRedirectURI 返回配置中固定的回调地址。
// 授权请求与 code 换 token 必须使用同一个、且与开放平台登记逐字一致的值，
// 因此不再按浏览器 Origin / Host 动态拼装（localhost、orb.local 访问时会导致 20029）。
func (h *Handler) oauthRedirectURI() string {
	if v := strings.TrimSpace(h.cfg.Snapshot().Feishu.OAuthRedirectURI); v != "" {
		return v
	}
	return config.DefaultOAuthRedirectURI
}

func (h *Handler) issueOAuthState(record oauthStateRecord) string {
	buf := make([]byte, 16)
	_, _ = rand.Read(buf)
	st := record.purpose + "_" + hex.EncodeToString(buf)
	now := time.Now()
	h.oauthStates.Range(func(k, v interface{}) bool {
		rec, ok := v.(oauthStateRecord)
		if ok && now.After(rec.expiresAt) {
			h.oauthStates.Delete(k)
		}
		return true
	})
	record.expiresAt = now.Add(oauthStateTTL)
	h.oauthStates.Store(st, record)
	return st
}

func (h *Handler) consumeOAuthState(st string) (oauthStateRecord, bool) {
	v, ok := h.oauthStates.LoadAndDelete(st)
	rec, valid := v.(oauthStateRecord)
	return rec, ok && valid && time.Now().Before(rec.expiresAt)
}

// writeOAuthResultPage 输出授权结果页（所有动态内容均已转义）
func writeOAuthResultPage(w http.ResponseWriter, status int, ok bool, title, detail, userName string, origins ...string) {
	actionBtn := ""
	if !ok {
		actionBtn = `<a class="btn-action" href="/login">返回登录</a>`
	}
	icon, color := "✕", "#dc2626"
	if ok {
		icon, color = "✓", "#16a34a"
	}
	nameJSON, _ := json.Marshal(userName)
	script := ""
	if ok && len(origins) > 0 && origins[0] != "" {
		originJSON, _ := json.Marshal(origins[0])
		script = fmt.Sprintf(`<script>
  if (window.opener) {
    try { window.opener.postMessage({ type: 'FEISHU_AUTH_SUCCESS', name: %s }, %s); } catch (e) {}
    setTimeout(function () { window.close(); }, 1500);
  } else {
    setTimeout(function () { window.location.href = '/'; }, 1500);
  }
</script>`, string(nameJSON), string(originJSON))
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(status)
	fmt.Fprintf(w, `<!DOCTYPE html>
<html lang="zh-CN">
<head>
<meta charset="UTF-8">
<meta name="viewport" content="width=device-width, initial-scale=1">
<title>%s</title>
<style>
  body { margin:0; height:100vh; display:flex; align-items:center; justify-content:center; background:#f6f7f9;
         font-family:-apple-system,BlinkMacSystemFont,"PingFang SC","Segoe UI",Roboto,sans-serif; color:#1f2329; }
  .card { width:380px; background:#fff; border:1px solid #e5e7eb; border-radius:12px; padding:32px 28px; text-align:center;
          box-shadow:0 1px 2px rgba(16,24,40,.04),0 8px 24px rgba(16,24,40,.06); }
  .icon { width:44px; height:44px; margin:0 auto 14px; border-radius:50%%; display:flex; align-items:center; justify-content:center;
          font-size:22px; font-weight:600; color:#fff; background:%s; }
  h2 { margin:0 0 8px; font-size:17px; font-weight:600; }
  p { margin:6px 0 0; font-size:13px; line-height:1.6; color:#646a73; word-break:break-all; }
  .btn-action { display:inline-block; margin-top:20px; padding:8px 20px; border-radius:6px; background:#2563eb; color:#fff; text-decoration:none; font-size:14px; font-weight:500; transition:background .15s; }
  .btn-action:hover { background:#1d4ed8; }
</style>
</head>
<body><div class="card"><div class="icon">%s</div><h2>%s</h2><p>%s</p>%s</div>%s</body>
</html>`, html.EscapeString(title), color, icon, html.EscapeString(title), detail, actionBtn, script)
}

func NewHandler(cfg *config.AppConfig, svc *service.WorkbenchService) *Handler {
	return &Handler{
		cfg: cfg,
		svc: svc,
	}
}

// RegisterRoutes 注册 RESTful API 路由。public 路由不要求登录会话（OAuth 开始/回调、健康检查、登录页所需接口）。
func (h *Handler) RegisterRoutes(mux *http.ServeMux) {
	routes := []struct {
		pattern string
		fn      func(*Handler, http.ResponseWriter, *http.Request)
		public  bool
	}{
		{"/api/health", (*Handler).handleHealth, true},
		{"/api/auth/options", (*Handler).handleAuthOptions, true},
		{"/api/auth/login", (*Handler).handleAuthLogin, true},
		{"/api/auth/mock-login", (*Handler).handleMockLogin, true},
		{"/api/auth/me", (*Handler).handleAuthMe, false},
		{"/api/auth/logout", (*Handler).handleAuthLogout, false},
		{"/api/config", (*Handler).handleConfig, false},
		{"/api/system-config", (*Handler).handleSystemSettings, false},
		{"/api/personal-config", (*Handler).handlePersonalSettings, false},
		{"/api/project-config", (*Handler).handleProjectSettings, false},
		{"/api/project-profile", (*Handler).handleProjectProfile, false},
		{"/api/tasks", (*Handler).handleTasks, false},
		{"/api/tasks/", (*Handler).handleTaskByID, false},
		{"/api/tasks-sync", (*Handler).handleSyncBitable, false},
		{"/api/tasks-reorder", (*Handler).handleReorderTasks, false},
		{"/api/cell-sync", (*Handler).handleCellSync, false},
		{"/api/bitable/fields", (*Handler).handleBitableFields, false},
		{"/api/list-columns", (*Handler).handleListColumns, false},
		{"/api/bitable/tables", (*Handler).handleBitableTables, false},
		{"/api/bitable/status-options", (*Handler).handleStatusOptions, false},
		{"/api/tasks-dispatch", (*Handler).handleDispatchTask, false},
		{"/api/conversations", (*Handler).handleConversationsList, false},
		{"/api/conversation-pins", (*Handler).handleConversationPins, false},
		{"/api/link-titles", (*Handler).handleLinkTitles, false},
		{"/api/workspace/browse", (*Handler).handleWorkspaceBrowse, false},
		{"/api/workspace/links", (*Handler).handleWorkspaceLinks, false},
		{"/api/workspace/links/remove", (*Handler).handleWorkspaceLinkRemove, false},
		{"/api/workspace/copy", (*Handler).handleWorkspaceCopy, false},
		{"/api/conversations/", (*Handler).handleConversations, false},

		// 可配置清单（定义：登录用户可读、管理员可改；数据读本地缓存；手工同步异步触发）
		{"/api/media-proxy", (*Handler).handleMediaProxy, false},
		{"/api/lists", (*Handler).handleLists, false},
		{"/api/lists/", (*Handler).handleListByID, false},
		{"/api/projects", (*Handler).handleProjects, false},
		{"/api/projects/global-links", (*Handler).handleProjectGlobalLinkAdd, false},
		{"/api/projects/global-links/remove", (*Handler).handleProjectGlobalLinkRemove, false},
		{"/api/lists-reorder", (*Handler).handleListsReorder, false},
		// 个人中心 · 项目配置：我的提示词 / 我的 Skill（按项目，X-Workbench-Project 指定）、跨项目复制开发机与 Git
		{"/api/my/prompts", (*Handler).handleMyPrompts, false},
		{"/api/my/skills", (*Handler).handleMySkills, false},
		{"/api/my/skills/", (*Handler).handleMySkillByID, false},
		{"/api/project-profile/copy", (*Handler).handleProjectProfileCopy, false},
		{"/api/list-items", (*Handler).handleListItems, false},

		// 通用 AI 能力配置（管理员）
		{"/api/ai-config", (*Handler).handleAIConfig, false},
		{"/api/ai-config/test", (*Handler).handleAIConfigTest, false},

		// 飞书个人身份授权（绑定令牌需已登录；回调本身公开，用 state 区分登录与绑定）
		{"/api/feishu/auth/status", (*Handler).handleAuthStatus, false},
		{"/api/feishu/oauth/url", (*Handler).handleOAuthURL, false},
		{"/api/feishu/oauth/callback", (*Handler).handleOAuthCallback, true},
		{"/api/feishu/auth/token", (*Handler).handleManualToken, false},
		{"/api/feishu/auth/clear", (*Handler).handleClearAuth, false},
		{"/api/feishu/auth/test-bitable", (*Handler).handleTestBitable, false},
		{"/api/user-avatars", (*Handler).handleUserAvatars, false},

		{"/api/admin/users", (*Handler).handleAdminUsers, false},
		{"/api/admin/users/", (*Handler).handleAdminUserByID, false},

		// 本人私密开发信息云文档（开发机 / Git 连接信息，仅本人可见）
		{"/api/dev-doc", (*Handler).handleDevDoc, false},
		{"/api/dev-doc/rotate", (*Handler).handleRotateDevDoc, false},
	}
	for _, rt := range routes {
		mux.HandleFunc(rt.pattern, h.projectRoute(rt.pattern, rt.fn, rt.public))
	}
}

// syncWriteTimeout 「刷新多维表格」接口的写超时（其余接口沿用服务端 30 秒）
const syncWriteTimeout = 3 * time.Minute

type syncRequestedAtKey struct{}

func withSyncRequestedAt(ctx context.Context, t time.Time) context.Context {
	return context.WithValue(ctx, syncRequestedAtKey{}, t)
}

func syncRequestedAt(ctx context.Context) time.Time {
	t, _ := ctx.Value(syncRequestedAtKey{}).(time.Time)
	return t
}

const (
	maxRequestBody  = 1 << 20 // 1MB
	maxErrorMsgRune = 300
)

// allowedOriginHosts 允许跨 Host 访问写接口的本地来源（端口任意）
var allowedOriginHosts = map[string]bool{
	"127.0.0.1":                true,
	"localhost":                true,
	"ibpc-workbench.orb.local": true,
}

func isWriteMethod(m string) bool {
	switch m {
	case http.MethodPost, http.MethodPut, http.MethodPatch, http.MethodDelete:
		return true
	}
	return false
}

// originAllowed 校验 Origin：host 与请求 Host 一致，或为本机/OrbStack 域名（端口任意）
func originAllowed(origin, reqHost string) bool {
	u, err := url.Parse(origin)
	if err != nil || u.Host == "" {
		return false
	}
	if strings.EqualFold(u.Host, reqHost) {
		return true
	}
	return allowedOriginHosts[strings.ToLower(u.Hostname())]
}

// guard 写接口防护：请求体大小限制、Origin 同源校验、Content-Type 必须为 application/json。
// public 为 false 时还要求有效登录会话，并把飞书客户端切到该用户的个人令牌。
func (h *Handler) guard(next http.HandlerFunc, public bool) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		// 附件上传：multipart、体积上限由处理函数按飞书限制自行控制，读写超时放宽到 3 分钟
		isUpload := r.Method == http.MethodPost && strings.HasPrefix(r.URL.Path, "/api/conversations/") && strings.HasSuffix(r.URL.Path, "/send")
		mediaType, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type"))
		isListUpload := r.Method == http.MethodPost && mediaType == "multipart/form-data" && (isNewListRecordPath(r.URL.Path) || r.URL.Path == "/api/my/skills")
		if isUpload || isListUpload {
			rc := http.NewResponseController(w)
			_ = rc.SetReadDeadline(time.Now().Add(syncWriteTimeout))
			_ = rc.SetWriteDeadline(time.Now().Add(syncWriteTimeout))
		} else if r.Body != nil {
			r.Body = http.MaxBytesReader(w, r.Body, maxRequestBody)
		}
		if isWriteMethod(r.Method) {
			if origin := r.Header.Get("Origin"); origin != "" && !originAllowed(origin, r.Host) {
				h.error(w, http.StatusForbidden, "跨站请求被拒绝")
				return
			}
			mt, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
			if isUpload || isListUpload {
				if err != nil || mt != "multipart/form-data" {
					h.error(w, http.StatusUnsupportedMediaType, "Content-Type 必须为 multipart/form-data")
					return
				}
			} else if err != nil || mt != "application/json" {
				h.error(w, http.StatusUnsupportedMediaType, "Content-Type 必须为 application/json")
				return
			}
		}
		if public {
			next(w, r)
			return
		}
		user, ok := h.authenticate(r)
		if !ok {
			h.loginRequired(w)
			return
		}
		if h.project != nil && !service.CanAccessProject(h.svc.GetProject(h.project.ID), user) {
			h.error(w, http.StatusNotFound, "项目不存在或无权访问")
			return
		}
		r = r.WithContext(withUser(r.Context(), user))
		if r.URL.Path == "/api/tasks-sync" {
			// 刷新多维表格要排队等飞书令牌锁（后台同步可能正占着），再完整拉一遍，常超过服务端 30 秒写超时，
			// 被断开后反代报 502。只对这个接口放宽写超时，并记下到达时间供排队期间去重。
			_ = http.NewResponseController(w).SetWriteDeadline(time.Now().Add(syncWriteTimeout))
			r = r.WithContext(withSyncRequestedAt(r.Context(), time.Now()))
		}
		// 只读本地数据不能排在飞书令牌锁后面。后台同步（开发清单、话题消息、新消息检查）会占着这把锁打飞书。
		// 开发清单、字段、状态选项和登录身份都只读缓存；飞书刷新在后台进行，或由「刷新多维表格」显式触发。
		listAction := ""
		if r.Method == http.MethodPost && strings.HasPrefix(r.URL.Path, "/api/lists/") {
			_, listAction, _ = strings.Cut(strings.Trim(strings.TrimPrefix(r.URL.Path, "/api/lists/"), "/"), "/")
		}
		if listAction == "records" || ((r.Method == http.MethodGet || r.Method == http.MethodHead) && r.URL.Query().Get("preview") == "1") {
			_ = http.NewResponseController(w).SetWriteDeadline(time.Now().Add(syncWriteTimeout))
		}
		if r.Method == http.MethodPost && (isConversationSummaryPath(r.URL.Path) || listAction == "ai-assist" || listAction == "sync") {
			_ = http.NewResponseController(w).SetWriteDeadline(time.Now().Add(syncWriteTimeout))
			next(w, r)
			return
		}
		if isLocalRead(r) || (r.Method == http.MethodPost && r.URL.Path == "/api/feishu/auth/token") {
			next(w, r)
			return
		}
		openID := user.OpenID
		if r.URL.Path == "/api/tasks-sync" {
			openID = model.SeedAdminOpenID
		}
		h.svc.WithActor(openID, func() {
			if h.project != nil && !service.CanAccessProject(h.svc.GetProject(h.project.ID), user) {
				h.error(w, http.StatusNotFound, "项目不存在或无权访问")
				return
			}
			next(w, r)
		})
	}
}

// isLocalRead 是否为不访问飞书、只读本地缓存的 GET。写操作和确需飞书的读仍要走飞书令牌锁。
//
// 后台同步（开发清单 / 清单 / 会话消息）会在 actorMu 内连续调飞书，一轮要十几秒到几十秒。
// 页面首屏要的会话列表、清单定义与缓存数据、授权状态、个人配置都只读本地缓存，
// 一旦漏掉就会被整轮同步堵在后面，表现为「刷新页面非常慢」（2026-11-13 反馈）。
func isLocalRead(r *http.Request) bool {
	if r.Method != http.MethodGet {
		return false
	}
	switch r.URL.Path {
	case "/api/auth/me", "/api/config", "/api/projects", "/api/personal-config", "/api/project-config", "/api/project-profile", "/api/tasks",
		"/api/bitable/fields", "/api/bitable/status-options", "/api/user-avatars",
		// 会话列表、置顶、可配置清单（定义 / 缓存数据 / 条目）、单元格同步状态、
		// 本人私密开发信息文档：全部只读本地存储。
		// 注：/api/feishu/auth/status 依赖中间件按登录用户装载令牌（AuthInfo/GetUserAuth），不能放进来。
		"/api/conversations", "/api/conversation-pins",
		"/api/lists", "/api/list-items",
		"/api/cell-sync", "/api/dev-doc", "/api/workspace/links", "/api/workspace/browse",
		"/api/my/prompts", "/api/my/skills":
		return true
	default:
		// 清单详情/数据（/api/lists/<id>、/api/lists/<id>/data）只读缓存；POST 的 /sync 走不到这里。
		if strings.HasPrefix(r.URL.Path, "/api/lists/") {
			return true
		}
		if taskPath, ok := strings.CutPrefix(r.URL.Path, "/api/tasks/"); ok {
			if id, action, found := strings.Cut(taskPath, "/"); id != "" && found && action == "conversations" {
				return true
			}
		}
		return isCachedMessageRead(r)
	}
}

// isCachedMessageRead 是否为「只读本地消息缓存」的 GET。发消息和资源下载仍要走飞书令牌锁。
func isCachedMessageRead(r *http.Request) bool {
	if r.Method != http.MethodGet {
		return false
	}
	const prefix = "/api/conversations/"
	if !strings.HasPrefix(r.URL.Path, prefix) {
		return false
	}
	rest := strings.Trim(strings.TrimPrefix(r.URL.Path, prefix), "/")
	parts := strings.Split(rest, "/")
	return len(parts) == 2 && parts[0] != "" && parts[1] == "messages"
}

// truncateRunes 截断过长文本（避免把飞书原始响应体全文透出）
func truncateRunes(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n]) + "…"
}

// publicUserAuth 对外输出的授权信息（不含 access_token / refresh_token）
type publicUserAuth struct {
	Name            string    `json:"name"`
	OpenID          string    `json:"open_id"`
	AvatarURL       string    `json:"avatar_url,omitempty"`
	Email           string    `json:"email,omitempty"`
	AuthType        string    `json:"auth_type"`
	ExpiresAt       time.Time `json:"expires_at"`
	RefreshExpireAt time.Time `json:"refresh_expire_at"`
	AuthorizedAt    time.Time `json:"authorized_at"`
}

func toPublicUserAuth(a *model.FeishuUserAuth) *publicUserAuth {
	if a == nil {
		return nil
	}
	return &publicUserAuth{
		Name:            a.Name,
		OpenID:          a.OpenID,
		AvatarURL:       a.AvatarURL,
		Email:           a.Email,
		AuthType:        a.AuthType,
		ExpiresAt:       a.ExpiresAt,
		RefreshExpireAt: a.RefreshExpireAt,
		AuthorizedAt:    a.AuthorizedAt,
	}
}

// validTaskStatuses 状态更新允许的枚举值（与 model.TaskStatus 一致）
var validTaskStatuses = map[model.TaskStatus]bool{
	model.StatusPending:    true,
	model.StatusInProgress: true,
	model.StatusReview:     true,
	model.StatusDone:       true,
	model.StatusBlocked:    true,
}

func (h *Handler) json(w http.ResponseWriter, status int, data any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(data)
}

func (h *Handler) error(w http.ResponseWriter, status int, msg string) {
	h.json(w, status, map[string]interface{}{
		"code": status,
		"msg":  truncateRunes(msg, maxErrorMsgRune),
	})
}

// codeNeedAuth 未完成 / 已失效个人授权时的业务码（前端据此提示「去授权」）
const codeNeedAuth = 40100

// isUserAuthError 是否为「需要（重新）完成飞书个人授权」类错误
func isUserAuthError(err error) bool {
	return err != nil && (errors.Is(err, feishu.ErrUserAuthRequired) || errors.Is(err, feishu.ErrUserAuthExpired))
}

// authErrorBody 个人授权缺失 / 失效时的统一响应体（HTTP 401）
func authErrorBody(err error) map[string]interface{} {
	return map[string]interface{}{
		"code":      codeNeedAuth,
		"msg":       truncateRunes(err.Error(), maxErrorMsgRune),
		"need_auth": true,
	}
}

// serviceError 输出服务层错误：个人授权类错误统一 401 + need_auth，其余按 status 返回 prefix+错误
func (h *Handler) serviceError(w http.ResponseWriter, status int, prefix string, err error) {
	if isUserAuthError(err) {
		h.json(w, http.StatusUnauthorized, authErrorBody(err))
		return
	}
	switch {
	case errors.Is(err, service.ErrRemoteMessageNotFound), errors.Is(err, service.ErrAuthMismatch):
		// 话题在飞书里已不存在 / 个人授权与登录人不一致：请求本身没问题，但当前状态下做不了
		h.error(w, http.StatusConflict, err.Error())
		return
	case errors.Is(err, service.ErrDevProfileEmpty), errors.Is(err, service.ErrNoActor), errors.Is(err, service.ErrCrossListItems):
		h.error(w, http.StatusBadRequest, err.Error())
		return
	}
	h.error(w, status, prefix+err.Error())
}

func (h *Handler) handleHealth(w http.ResponseWriter, r *http.Request) {
	h.json(w, http.StatusOK, map[string]interface{}{
		"status":  "ok",
		"app":     "iBPC开发工作台",
		"version": "1.0.0",
		"mock":    h.cfg.Snapshot().Server.Mock,
	})
}

// safeConfigFor 返回登录人看到的配置：
//   - developer 一律是本人的画像（密码 / Token 已打码；还没填姓名时用飞书姓名），绝不是别人的；
//   - 成员再裁掉租户配置（飞书应用 / 群 / 回调、多维表格 token、监听地址等），只留页面必需的字段。
func (h *Handler) safeConfigFor(u *model.WorkbenchUser) config.SafeConfigForWeb {
	out := h.cfg.ToSafeWeb()
	actor := service.ActorFromUser(u)
	dev := h.svc.EffectiveDevProfile(actor.OpenID)
	if strings.TrimSpace(dev.DeveloperName) == "" {
		dev.DeveloperName = actor.Name
	}
	out.Developer = config.MaskDeveloperProfile(dev)
	if !h.canManageProject(u) {
		out = out.ForMember()
	} else if h.project != nil {
		out.Feishu.AppID, out.Feishu.AppSecret, out.Feishu.BaseURL, out.Feishu.OAuthRedirectURI = "", "", "", ""
		out.Server = config.ServerConfig{Mock: out.Server.Mock}
	}
	return out
}

func (h *Handler) handleConfig(w http.ResponseWriter, r *http.Request) {
	u := userFrom(r)
	switch r.Method {
	case http.MethodGet:
		h.json(w, http.StatusOK, map[string]interface{}{
			"code": 0,
			"data": h.safeConfigFor(u),
		})
	case http.MethodPost:
		if h.project != nil {
			h.error(w, http.StatusMethodNotAllowed, "请使用项目配置或个人配置接口")
			return
		}
		if u == nil {
			h.loginRequired(w)
			return
		}
		var req config.SafeConfigForWeb
		req.Bitable.Enabled = h.cfg.Snapshot().Bitable.Enabled
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			h.error(w, http.StatusBadRequest, "解析配置参数失败: "+err.Error())
			return
		}
		isAdmin := u.Role == model.RoleAdmin
		// 租户级配置（飞书应用、群、回调、多维表格等）只有管理员能改
		if isAdmin {
			if err := h.svc.SaveProjectSettings(req); err != nil {
				h.error(w, http.StatusInternalServerError, "保存配置失败: "+err.Error())
				return
			}
		}
		// 开发者画像（开发机 / Git）每个人（含管理员）只保存自己的那份
		if _, err := h.svc.SaveDevProfile(service.ActorFromUser(u), req.Developer); err != nil {
			h.serviceError(w, http.StatusInternalServerError, "保存配置失败: ", err)
			return
		}
		if !isAdmin {
			h.json(w, http.StatusOK, map[string]interface{}{
				"code":          0,
				"msg":           "已保存个人开发机与 Git 配置",
				"personal_only": true,
				"data":          h.safeConfigFor(u),
			})
			return
		}
		h.json(w, http.StatusOK, map[string]interface{}{
			"code": 0,
			"msg":  "配置已成功保存并生效",
			"data": h.safeConfigFor(u),
		})
	default:
		h.error(w, http.StatusMethodNotAllowed, "Method not allowed")
	}
}

func (h *Handler) handleTasks(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		h.error(w, http.StatusMethodNotAllowed, "Method not allowed")
		return
	}

	onlyMine := r.URL.Query().Get("only_mine") == "true" || r.URL.Query().Get("only_mine") == "1"
	status := r.URL.Query().Get("status")

	actorName, actorOpenID := "", ""
	if u := userFrom(r); u != nil {
		actor := service.ActorFromUser(u)
		actorName, actorOpenID = h.svc.FilterName(actor), actor.OpenID
	}
	// data 是本地缓存，立刻返回；syncing 表示后台正在从飞书刷新开发清单。
	tasks, syncing := h.svc.ListTasks(onlyMine, status, actorName, actorOpenID)
	h.json(w, http.StatusOK, map[string]interface{}{
		"code":    0,
		"data":    tasks,
		"total":   len(tasks),
		"syncing": syncing,
	})
}

// handleReorderTasks 调整开发清单同一分组内的显示顺序（全员共用一份，仅管理员可调），并回写多维表格「排序」
func (h *Handler) handleReorderTasks(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		h.error(w, http.StatusMethodNotAllowed, "Method not allowed")
		return
	}
	if _, ok := h.requireAdmin(w, r); !ok {
		return
	}
	var req struct {
		TaskIDs []string `json:"task_ids"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		h.error(w, http.StatusBadRequest, "参数解析失败: "+err.Error())
		return
	}
	if err := h.svc.ReorderTasks(req.TaskIDs); err != nil {
		status := http.StatusInternalServerError
		if errors.Is(err, service.ErrReorderStale) {
			status = http.StatusConflict
		}
		h.error(w, status, err.Error())
		return
	}
	h.json(w, http.StatusOK, map[string]interface{}{"code": 0, "msg": "顺序已调整"})
}

func (h *Handler) handleSyncBitable(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		h.error(w, http.StatusMethodNotAllowed, "Method not allowed")
		return
	}

	onlyMine := r.URL.Query().Get("only_mine") == "true"
	forceRefresh := r.URL.Query().Get("force") != "false"
	snap := h.cfg.Snapshot()
	if !snap.Bitable.Enabled || (h.project != nil && (snap.Bitable.AppToken == "" || snap.Bitable.TableID == "")) {
		msg := "多维表格同步已关闭"
		if snap.Bitable.Enabled {
			msg = "当前项目尚未配置开发数据源"
		}
		h.json(w, http.StatusOK, map[string]any{"code": 0, "msg": msg, "data": map[string]bool{"skipped": true}})
		return
	}
	count, reused, err := h.svc.SyncFromBitableAfter(false, forceRefresh, syncRequestedAt(r.Context()))
	if reused {
		log.Printf("🔄 手动刷新多维表格：排队期间已有全量同步完成，直接返回最新结果（%d 项）", count)
	}
	if err != nil {
		h.error(w, http.StatusInternalServerError, "同步多维表格失败: "+err.Error())
		return
	}

	if onlyMine {
		actor := service.ActorFromUser(userFrom(r))
		count = len(h.svc.GetTasksFor(true, "", actor.Name, actor.OpenID))
	}
	fields := h.svc.GetBitableFields()

	h.json(w, http.StatusOK, map[string]interface{}{
		"code": 0,
		"msg":  "多维表格开发项与动态字段同步成功",
		"data": map[string]interface{}{
			"synced_count": count,
			"fields":       fields,
		},
	})
}

// handleListColumns 开发清单列表的显示列：登录用户可读，仅管理员可改（全员共用一份）
func (h *Handler) handleListColumns(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		cols, set := h.svc.ListColumns()
		h.json(w, http.StatusOK, map[string]interface{}{
			"code": 0,
			"data": map[string]interface{}{"columns": cols, "configured": set, "editable": h.svc.ListColumnsEditable()},
		})
	case http.MethodPut:
		if _, ok := h.requireAdmin(w, r); !ok {
			return
		}
		var req struct {
			Columns  []string `json:"columns"`
			Editable []string `json:"editable"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			h.error(w, http.StatusBadRequest, "参数解析失败: "+err.Error())
			return
		}
		cols, editable, err := h.svc.SaveListColumnsConfig(req.Columns, req.Editable)
		if err != nil {
			h.error(w, http.StatusInternalServerError, "保存失败: "+err.Error())
			return
		}
		h.json(w, http.StatusOK, map[string]interface{}{
			"code": 0, "msg": "列配置已保存",
			"data": map[string]interface{}{"columns": cols, "configured": true, "editable": editable},
		})
	default:
		h.error(w, http.StatusMethodNotAllowed, "Method not allowed")
	}
}

func (h *Handler) handleBitableFields(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		h.error(w, http.StatusMethodNotAllowed, "Method not allowed")
		return
	}
	fields := h.svc.GetBitableFields()
	h.json(w, http.StatusOK, map[string]interface{}{
		"code": 0,
		"data": fields,
	})
}

func (h *Handler) handleTaskByID(w http.ResponseWriter, r *http.Request) {
	path := strings.TrimSuffix(strings.TrimPrefix(r.URL.Path, "/api/tasks/"), "/")
	parts := strings.Split(path, "/")
	taskID := parts[0]

	if taskID == "" {
		h.error(w, http.StatusBadRequest, "缺少任务 ID")
		return
	}
	if len(parts) > 2 {
		h.error(w, http.StatusNotFound, "接口不存在")
		return
	}

	// 路由: /api/tasks/{id}
	if len(parts) == 1 {
		if r.Method != http.MethodGet {
			h.error(w, http.StatusMethodNotAllowed, "Method not allowed")
			return
		}
		task := h.svc.GetTaskByID(taskID)
		if task == nil {
			h.error(w, http.StatusNotFound, "任务未找到")
			return
		}
		h.json(w, http.StatusOK, map[string]interface{}{
			"code": 0,
			"data": task,
		})
		return
	}

	switch parts[1] {
	case "status":
		// 路由: /api/tasks/{id}/status
		h.handleTaskStatus(w, r, taskID)
	case "cell":
		// 路由: /api/tasks/{id}/cell  PUT {field, value}：修改列表里的可编辑单元格（后台回写多维表格）
		h.handleTaskCell(w, r, taskID)
	case "cell-retry":
		// 路由: /api/tasks/{id}/cell-retry  POST {field?}：重试回写失败的单元格
		h.handleTaskCellRetry(w, r, taskID)
	case "conversations":
		// 路由: /api/tasks/{id}/conversations
		h.handleTaskConversations(w, r, taskID)
	default:
		h.error(w, http.StatusNotFound, "接口不存在")
	}
}

// updateTaskStatusReq 状态更新请求：status_option（多维表格「开发状态」真实选项）优先，兼容旧的内部枚举 status
type updateTaskStatusReq struct {
	Status        model.TaskStatus `json:"status"`
	StatusOption  string           `json:"status_option"`
	SyncToBitable bool             `json:"sync_to_bitable"`
}

func (h *Handler) handleTaskStatus(w http.ResponseWriter, r *http.Request, taskID string) {
	if r.Method != http.MethodPut && r.Method != http.MethodPost {
		h.error(w, http.StatusMethodNotAllowed, "Method not allowed")
		return
	}
	var req updateTaskStatusReq
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		h.error(w, http.StatusBadRequest, "参数解析失败: "+err.Error())
		return
	}
	option := strings.TrimSpace(req.StatusOption)
	if option == "" && !validTaskStatuses[req.Status] {
		h.error(w, http.StatusBadRequest, "无效的任务状态: "+string(req.Status))
		return
	}
	if h.svc.GetTaskByID(taskID) == nil {
		h.error(w, http.StatusNotFound, "任务未找到")
		return
	}

	if option != "" {
		h.updateTaskStatusOption(w, taskID, option)
		return
	}

	updated, err := h.svc.UpdateTaskStatus(taskID, req.Status, req.SyncToBitable)
	if err != nil {
		if errors.Is(err, service.ErrWritebackFailed) {
			// 旧接口语义：本地已更新成功，仅回写多维表格失败：返回成功并附带警告
			h.json(w, http.StatusOK, map[string]interface{}{
				"code":    0,
				"msg":     "状态已在本地更新，但回写多维表格失败",
				"warning": truncateRunes(err.Error(), maxErrorMsgRune),
				"data":    updated,
			})
			return
		}
		h.serviceError(w, http.StatusInternalServerError, "更新任务状态失败: ", err)
		return
	}
	h.json(w, http.StatusOK, map[string]interface{}{
		"code": 0,
		"msg":  "状态更新成功",
		"data": updated,
	})
}

// updateTaskStatusOption 按多维表格真实选项更新状态：先回写多维表格，成功后才更新本地；
// 回写失败（ErrWritebackFailed）时本地未修改，按失败返回 502。
func (h *Handler) updateTaskStatusOption(w http.ResponseWriter, taskID, option string) {
	updated, err := h.svc.UpdateTaskStatusOption(taskID, option)
	if err != nil {
		if errors.Is(err, feishu.ErrInvalidSelectOption) {
			h.error(w, http.StatusBadRequest, err.Error())
			return
		}
		if isUserAuthError(err) {
			h.json(w, http.StatusUnauthorized, authErrorBody(err))
			return
		}
		if errors.Is(err, service.ErrWritebackFailed) {
			h.error(w, http.StatusBadGateway, "回写多维表格失败，本地状态未修改: "+err.Error())
			return
		}
		h.error(w, http.StatusInternalServerError, "更新任务状态失败: "+err.Error())
		return
	}
	msg := "状态已更新并回写多维表格"
	if h.svc.IsOffline() {
		msg = "状态已更新（离线模拟，未回写飞书）"
	}
	h.json(w, http.StatusOK, map[string]interface{}{"code": 0, "msg": msg, "data": updated})
}

// handleStatusOptions 返回多维表格「开发状态」列的真实选项与列名
func (h *Handler) handleStatusOptions(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		h.error(w, http.StatusMethodNotAllowed, "Method not allowed")
		return
	}
	names, ids, field := h.svc.StatusOptions()
	h.json(w, http.StatusOK, map[string]any{
		"code": 0, "data": map[string]any{"options": names, "option_ids": ids, "field": field},
	})
}

func (h *Handler) handleTaskConversations(w http.ResponseWriter, r *http.Request, taskID string) {
	switch r.Method {
	case http.MethodGet:
		convs := h.svc.GetTaskConversations(taskID)
		h.json(w, http.StatusOK, map[string]interface{}{
			"code": 0,
			"data": convs,
		})
	case http.MethodPost:
		var req struct {
			Title            string   `json:"title"`
			Prompt           string   `json:"prompt"`
			AttachDevProfile bool     `json:"attach_dev_profile"`
			RepoIDs          []string `json:"repo_ids"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			h.error(w, http.StatusBadRequest, "参数解析失败: "+err.Error())
			return
		}
		conv, err := h.svc.CreateConversation(service.ActorFromUser(userFrom(r)), taskID, req.Title, req.Prompt, req.AttachDevProfile, req.RepoIDs...)
		if err != nil {
			h.serviceError(w, http.StatusInternalServerError, "创建关联会话失败: ", err)
			return
		}
		h.json(w, http.StatusOK, map[string]interface{}{
			"code": 0,
			"msg":  "新会话已成功建立并关联至开发任务",
			"data": conv,
		})
	default:
		h.error(w, http.StatusMethodNotAllowed, "Method not allowed")
	}
}

func (h *Handler) handleDispatchTask(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		h.error(w, http.StatusMethodNotAllowed, "Method not allowed")
		return
	}

	var req model.DispatchTaskReq
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		h.error(w, http.StatusBadRequest, "解析请求体失败: "+err.Error())
		return
	}

	// 控制会话主题在 20 个字以内（允许不关联开发项，类似呆呆鸟发起自由问答）
	runes := []rune(strings.TrimSpace(req.ConversationTitle))
	if len(runes) == 0 {
		noItems := len(req.TaskIDs) == 0 && len(req.SourceItems) == 0 && strings.TrimSpace(req.SourceRecordID) == ""
		switch {
		case (strings.TrimSpace(req.TaskID) == "" || req.TaskID == "general") && noItems:
			req.ConversationTitle = "通用协同会话"
		case !noItems:
			// 多条目：由服务按条目生成默认标题
		default:
			h.error(w, http.StatusBadRequest, "会话主题不能为空")
			return
		}
	} else if len(runes) > 80 {
		req.ConversationTitle = string(runes[:80])
	}

	conv, initialMsg, err := h.svc.DispatchTask(service.ActorFromUser(userFrom(r)), req)
	if err != nil {
		h.serviceError(w, http.StatusInternalServerError, "发起协同话题失败: ", err)
		return
	}

	h.json(w, http.StatusOK, map[string]interface{}{
		"code": 0,
		"msg":  "协同话题已成功发起并建立会话",
		"data": map[string]interface{}{
			"conversation": conv,
			"initial_msg":  initialMsg,
		},
	})
}

func (h *Handler) handleConversationsList(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		h.error(w, http.StatusMethodNotAllowed, "Method not allowed")
		return
	}

	taskID := strings.TrimSpace(r.URL.Query().Get("task_id"))
	if taskID == "general" || taskID == "none" {
		convs := h.svc.GetGeneralConversations()
		h.json(w, http.StatusOK, map[string]interface{}{
			"code": 0,
			"data": h.visibleConversations(r, convs),
		})
		return
	}

	if taskID != "" {
		convs := h.svc.GetTaskConversations(taskID)
		h.json(w, http.StatusOK, map[string]interface{}{
			"code": 0,
			"data": h.visibleConversations(r, convs),
		})
		return
	}

	allConvs := h.svc.GetAllConversations()
	h.json(w, http.StatusOK, map[string]interface{}{
		"code": 0,
		"data": h.visibleConversations(r, allConvs),
	})
}

func (h *Handler) visibleConversations(r *http.Request, convs []*model.Conversation) []*model.Conversation {
	if len(convs) == 0 {
		return convs
	}
	actor := service.ActorFromUser(userFrom(r))
	return slices.DeleteFunc(convs, func(conv *model.Conversation) bool {
		return h.svc.ConversationUnavailable(conv.ID, actor.OpenID)
	})
}

func (h *Handler) handleConversations(w http.ResponseWriter, r *http.Request) {
	path := strings.TrimSuffix(strings.TrimPrefix(r.URL.Path, "/api/conversations/"), "/")
	parts := strings.Split(path, "/")
	convID := parts[0]

	if convID == "" {
		h.error(w, http.StatusBadRequest, "缺少会话 ID")
		return
	}

	// 消息资源代理：/api/conversations/{id}/messages/{feishu_msg_id}/resources/{key}?type=image|file
	if len(parts) == 5 && parts[1] == "messages" && parts[3] == "resources" {
		h.handleMessageResource(w, r, convID, parts[2], parts[4])
		return
	}

	// 文件页签：/api/conversations/{id}/files
	if len(parts) == 2 && parts[1] == "files" {
		h.handleConversationFiles(w, r, convID)
		return
	}

	// 话题绑定：/api/conversations/{id}/binding
	if len(parts) == 2 && parts[1] == "binding" {
		h.handleConversationBinding(w, r, convID)
		return
	}

	// 文字+附件合并发送：POST /api/conversations/{id}/send（multipart）
	if len(parts) == 2 && parts[1] == "send" {
		h.handleConversationSend(w, r, convID)
		return
	}
	if len(parts) == 2 && parts[1] == "title" {
		h.handleConversationTitle(w, r, convID)
		return
	}
	if len(parts) == 2 && parts[1] == "pin" {
		h.handleConversationPin(w, r, convID)
		return
	}

	if len(parts) == 2 && parts[1] == "summary" {
		h.handleConversationSummary(w, r, convID)
		return
	}

	// 其余子路径仅支持 /api/conversations/{id}/messages
	if len(parts) != 2 || parts[1] != "messages" {
		h.error(w, http.StatusNotFound, "接口不存在")
		return
	}

	if r.Method != http.MethodGet && r.Method != http.MethodPost {
		h.error(w, http.StatusMethodNotAllowed, "Method not allowed")
		return
	}
	if h.svc.GetConversation(convID) == nil {
		h.error(w, http.StatusNotFound, "会话不存在")
		return
	}

	// 路由: /api/conversations/{id}/messages
	// data 是本地缓存，立刻返回；syncing 表示后台正在增量（或冷缓存时全量）同步飞书。
	if r.Method == http.MethodGet {
		openID := ""
		if u := userFrom(r); u != nil {
			openID = u.OpenID
		}
		if h.svc.ConversationUnavailable(convID, openID) {
			h.error(w, http.StatusNotFound, "飞书话题已被删除")
			return
		}
		msgs, syncing := h.svc.GetConversationMessages(convID, openID)
		h.json(w, http.StatusOK, map[string]interface{}{
			"code":    0,
			"data":    msgs,
			"syncing": syncing,
		})
		return
	}

	var req model.SendMessageReq
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		h.error(w, http.StatusBadRequest, "参数解析失败: "+err.Error())
		return
	}
	if strings.TrimSpace(req.Content) == "" {
		h.error(w, http.StatusBadRequest, "发送内容不能为空")
		return
	}

	userMsg, botMsg, err := h.svc.SendMessage(service.ActorFromUser(userFrom(r)), convID, req)
	if err != nil {
		h.serviceError(w, http.StatusInternalServerError, "发送消息失败: ", err)
		return
	}

	h.json(w, http.StatusOK, map[string]interface{}{
		"code": 0,
		"data": map[string]interface{}{
			"user_msg": userMsg,
			"bot_msg":  botMsg,
		},
	})
}

// handleConversationBinding 设置话题绑定的开发项（多对多）。body 为 {"task_ids":[...]}，空数组表示清空全部绑定；
// 兼容旧的 {"task_id":"..."}（空字符串、general、none 表示去掉绑定）。两者都给时以 task_ids 为准。
// 与发消息相同：已登录的 admin / member 都可写，不额外要求管理员。
func (h *Handler) handleConversationBinding(w http.ResponseWriter, r *http.Request, convID string) {
	if r.Method != http.MethodPost && r.Method != http.MethodPut {
		h.error(w, http.StatusMethodNotAllowed, "Method not allowed")
		return
	}
	var req struct {
		TaskID  *string   `json:"task_id"`
		TaskIDs *[]string `json:"task_ids"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		h.error(w, http.StatusBadRequest, "参数解析失败: "+err.Error())
		return
	}
	var ids []string
	switch {
	case req.TaskIDs != nil:
		ids = *req.TaskIDs
	case req.TaskID != nil:
		ids = []string{*req.TaskID}
	default:
		h.error(w, http.StatusBadRequest, "请提供 task_ids（空数组表示清空绑定）")
		return
	}
	conv, err := h.svc.BindConversationTasks(convID, ids)
	if err != nil {
		switch {
		case errors.Is(err, storage.ErrConversationNotFound):
			h.error(w, http.StatusNotFound, "会话不存在")
		case errors.Is(err, service.ErrTaskNotFound):
			h.error(w, http.StatusBadRequest, "开发项不存在")
		default:
			h.serviceError(w, http.StatusInternalServerError, "更新话题绑定失败: ", err)
		}
		return
	}
	msg := "已清空话题绑定"
	if conv != nil && len(conv.TaskCodes) > 0 {
		msg = "已绑定到开发项 " + strings.Join(conv.TaskCodes, "、")
	}
	h.json(w, http.StatusOK, map[string]interface{}{
		"code": 0,
		"msg":  msg,
		"data": conv,
	})
}

// handleMessageResource 以本人身份代理下载会话消息中的图片/文件：只允许 GET；消息须属于该会话且内容引用了该资源（否则 404）；
// 结果缓存在 data_dir/media/。图片按内容嗅探输出 image/*，文件一律 application/octet-stream + attachment。
func (h *Handler) handleMessageResource(w http.ResponseWriter, r *http.Request, convID, msgID, key string) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		h.error(w, http.StatusMethodNotAllowed, "Method not allowed")
		return
	}
	typ := r.URL.Query().Get("type")
	if typ == "" {
		typ = feishu.ResTypeImage
	}
	actor := service.ActorFromUser(userFrom(r))
	res, err := h.svc.GetMessageResource(actor.OpenID, convID, msgID, key, typ)
	if err != nil {
		switch {
		case errors.Is(err, service.ErrResourceBadRequest):
			h.error(w, http.StatusBadRequest, "资源请求参数非法")
		case errors.Is(err, service.ErrResourceNotFound):
			h.error(w, http.StatusNotFound, "资源不存在")
		case errors.Is(err, feishu.ErrResourceTooLarge):
			h.error(w, http.StatusRequestEntityTooLarge, "资源超过 20MB 上限")
		default:
			h.serviceError(w, http.StatusBadGateway, "", err)
		}
		return
	}

	serveFileResource(w, r, res, sanitizeDownloadName(r.URL.Query().Get("name"), key))
}

// contentDisposition 图片内联（新标签页可直接预览），其余作为附件下载；文件名同时给 ASCII 兜底与 RFC 5987 UTF-8 编码
func contentDisposition(contentType, name string) string {
	disp := "attachment"
	if strings.HasPrefix(contentType, "image/") {
		disp = "inline"
	}
	fallback := strings.Map(func(r rune) rune {
		if r < 0x20 || r >= 0x7f || r == '"' || r == '\\' || r == ';' {
			return '_'
		}
		return r
	}, name)
	return disp + `; filename="` + fallback + `"; filename*=UTF-8''` + rfc5987Escape(name)
}

// rfc5987Escape 按 RFC 5987 attr-char 编码（字母数字与 !#$&+-.^_`|~ 原样，其余 %XX）
func rfc5987Escape(s string) string {
	const hex = "0123456789ABCDEF"
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || strings.IndexByte("!#$&+-.^_`|~", c) >= 0 {
			b.WriteByte(c)
			continue
		}
		b.WriteByte('%')
		b.WriteByte(hex[c>>4])
		b.WriteByte(hex[c&15])
	}
	return b.String()
}

// handleConversationFiles GET /api/conversations/{id}/files：会话里出现过的飞书云文档链接与附件（按时间倒序，已去重）
func (h *Handler) handleConversationFiles(w http.ResponseWriter, r *http.Request, convID string) {
	if r.Method != http.MethodGet {
		h.error(w, http.StatusMethodNotAllowed, "Method not allowed")
		return
	}
	files, err := h.svc.ConversationFiles(convID)
	if err != nil {
		if errors.Is(err, service.ErrResourceNotFound) {
			h.error(w, http.StatusNotFound, "会话不存在")
			return
		}
		h.serviceError(w, http.StatusInternalServerError, "读取会话文件失败: ", err)
		return
	}
	h.json(w, http.StatusOK, map[string]interface{}{"code": 0, "data": files})
}

// sanitizeDownloadName 下载文件名：去掉路径与控制字符，空时用资源 key
func sanitizeDownloadName(name, fallback string) string {
	name = strings.Map(func(r rune) rune {
		if r < 0x20 || r == 0x7f || r == '/' || r == '\\' || r == '"' {
			return -1
		}
		return r
	}, strings.TrimSpace(name))
	if rs := []rune(name); len(rs) > 200 {
		name = string(rs[:200])
	}
	if name == "" || name == "." || name == ".." {
		name = fallback
	}
	return name
}

// handleAuthStatus 获取当前飞书个人身份授权状态
func (h *Handler) handleAuthStatus(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		h.error(w, http.StatusMethodNotAllowed, "Method not allowed")
		return
	}

	auth := h.svc.GetUserAuth()
	info := h.svc.AuthInfo()
	isAuth := info.HasAuth && !info.NeedReauth
	h.json(w, http.StatusOK, map[string]interface{}{
		"code": 0,
		"data": map[string]interface{}{
			"is_authorized":      isAuth,
			"need_reauth":        info.NeedReauth,
			"auth_info":          info,
			"user_auth":          toPublicUserAuth(auth),
			"app_id":             h.cfg.Snapshot().Feishu.AppID,
			"oauth_redirect_uri": h.oauthRedirectURI(),
		},
	})
}

// handleOAuthURL 生成 OAuth2 授权 URL（回调地址固定取配置，忽略前端传入值）
func (h *Handler) handleOAuthURL(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		h.error(w, http.StatusMethodNotAllowed, "Method not allowed")
		return
	}

	redirectURI := h.oauthRedirectURI()
	origin := r.URL.Query().Get("origin")
	if origin == "" {
		callback, err := url.Parse(redirectURI)
		if err != nil {
			h.error(w, http.StatusBadRequest, "OAuth 回调地址无效")
			return
		}
		origin = callback.Scheme + "://" + callback.Host
	} else {
		parsed, err := url.Parse(origin)
		if err != nil || (parsed.Scheme != "http" && parsed.Scheme != "https") || parsed.User != nil ||
			origin != parsed.Scheme+"://"+parsed.Host || !originAllowed(origin, r.Host) {
			h.error(w, http.StatusBadRequest, "OAuth 窗口来源无效")
			return
		}
	}
	actor := service.ActorFromUser(userFrom(r))
	state := h.issueOAuthState(oauthStateRecord{purpose: oauthPurposeBind, origin: origin, openID: actor.OpenID})
	urlStr := h.svc.GenerateOAuthURL(redirectURI, state)
	h.json(w, http.StatusOK, map[string]interface{}{
		"code": 0,
		"data": map[string]interface{}{
			"url":          urlStr,
			"redirect_uri": redirectURI,
			"app_id":       h.cfg.Snapshot().Feishu.AppID,
		},
	})
}

// handleOAuthCallback 处理飞书 OAuth 回调。state 决定是工作台登录还是个人令牌绑定。
func (h *Handler) handleOAuthCallback(w http.ResponseWriter, r *http.Request) {
	h.finishOAuthCallback(w, r)
}

// handleManualToken 校验并保存直接填写的个人 user_access_token
func (h *Handler) handleManualToken(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		h.error(w, http.StatusMethodNotAllowed, "Method not allowed")
		return
	}

	var req model.ManualTokenReq
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		h.error(w, http.StatusBadRequest, "解析参数失败: "+err.Error())
		return
	}

	expected := ""
	if u := userFrom(r); u != nil {
		expected = u.OpenID
	}
	auth, err := h.svc.VerifyAndSaveManualTokenFor(expected, req.AccessToken)
	if err != nil {
		h.error(w, http.StatusBadRequest, err.Error())
		return
	}

	h.json(w, http.StatusOK, map[string]interface{}{
		"code": 0,
		"msg":  "飞书个人身份令牌验证绑定成功！",
		"data": toPublicUserAuth(auth),
	})
}

// handleClearAuth 清除并解除飞书个人身份授权
func (h *Handler) handleClearAuth(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		h.error(w, http.StatusMethodNotAllowed, "Method not allowed")
		return
	}

	// 只解除登录人自己的授权，绝不影响别人的令牌
	if err := h.svc.ClearUserAuth(service.ActorFromUser(userFrom(r)).OpenID); err != nil {
		h.serviceError(w, http.StatusInternalServerError, "清除个人授权失败: ", err)
		return
	}

	h.json(w, http.StatusOK, map[string]interface{}{
		"code": 0,
		"msg":  "已成功解除飞书个人身份授权，已恢复为应用身份默认访问",
	})
}

// handleTestBitable 测试当前身份对多维表格的读取权限
func (h *Handler) handleTestBitable(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		h.error(w, http.StatusMethodNotAllowed, "Method not allowed")
		return
	}
	res, err := h.svc.TestBitableAccess()
	if err != nil {
		h.error(w, http.StatusBadRequest, "测试多维表格权限失败: "+err.Error())
		return
	}

	h.json(w, http.StatusOK, map[string]interface{}{
		"code": 0,
		"msg":  "多维表格连接与权限测试通过！",
		"data": res,
	})
}

// handleBitableTables 获取当前授权可见的多维表格清单
func (h *Handler) handleBitableTables(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		h.error(w, http.StatusMethodNotAllowed, "Method not allowed")
		return
	}

	tables, err := h.svc.GetBitableTables()
	if err != nil {
		h.error(w, http.StatusBadRequest, "获取数据表列表失败: "+err.Error())
		return
	}

	auth := h.svc.GetUserAuth()
	isUserAuth := auth != nil && auth.AccessToken != ""

	h.json(w, http.StatusOK, map[string]interface{}{
		"code": 0,
		"data": map[string]interface{}{
			"tables":         tables,
			"current_target": h.cfg.Snapshot().Bitable.TableID,
			"is_user_auth":   isUserAuth,
		},
	})
}

// handleUserAvatars 获取所有团队人员姓名与飞书头像映射
func (h *Handler) handleUserAvatars(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		h.error(w, http.StatusMethodNotAllowed, "Method not allowed")
		return
	}
	avatars := h.svc.GetUserAvatars()
	h.json(w, http.StatusOK, map[string]interface{}{
		"code": 0,
		"data": avatars,
	})
}

// handleDevDoc 查询本人私密开发信息云文档（开发机 / Git 连接信息）的生成状态，看不到别人的
func (h *Handler) handleDevDoc(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		h.error(w, http.StatusMethodNotAllowed, "Method not allowed")
		return
	}
	h.json(w, http.StatusOK, map[string]interface{}{
		"code": 0,
		"data": h.devDocInfo(r),
	})
}

// handleRotateDevDoc 重新生成本人私密开发信息云文档（旧文档作废，并尽力删除），只影响本人
func (h *Handler) handleRotateDevDoc(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		h.error(w, http.StatusMethodNotAllowed, "Method not allowed")
		return
	}
	warning, err := h.svc.RotateDevDoc(service.ActorFromUser(userFrom(r)).OpenID)
	if err != nil {
		h.serviceError(w, http.StatusInternalServerError, "重新生成私密云文档失败: ", err)
		return
	}
	resp := map[string]interface{}{
		"code": 0,
		"msg":  "私密云文档已重新生成",
		"data": h.devDocInfo(r),
	}
	if warning != "" {
		resp["warning"] = truncateRunes(warning, maxErrorMsgRune)
	}
	h.json(w, http.StatusOK, resp)
}

func (h *Handler) devDocInfo(r *http.Request) map[string]interface{} {
	docURL, createdAt, fromHistory, ok := h.svc.GetDevDocDisplay(service.ActorFromUser(userFrom(r)).OpenID)
	info := map[string]interface{}{
		"exists":       ok,
		"url":          "",
		"created_at":   nil,
		"from_history": ok && fromHistory,
	}
	if ok {
		info["url"] = docURL
		if !createdAt.IsZero() {
			info["created_at"] = createdAt
		}
	}
	return info
}

// cellErrStatus 单元格编辑错误对应的 HTTP 状态
func cellErrStatus(err error) int {
	switch {
	case errors.Is(err, service.ErrCellForbidden):
		return http.StatusForbidden
	case errors.Is(err, service.ErrCellNotEditable):
		return http.StatusBadRequest
	}
	return http.StatusBadRequest
}

func (h *Handler) handleTaskCell(w http.ResponseWriter, r *http.Request, taskID string) {
	if r.Method != http.MethodPut {
		h.error(w, http.StatusMethodNotAllowed, "Method not allowed")
		return
	}
	u := userFrom(r)
	if u == nil {
		h.error(w, http.StatusUnauthorized, "请先登录")
		return
	}
	var req struct {
		Field string `json:"field"`
		Value string `json:"value"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		h.error(w, http.StatusBadRequest, "参数解析失败: "+err.Error())
		return
	}
	updated, err := h.svc.EditTaskCell(service.ActorFromUser(u), h.canManageProject(u), taskID, req.Field, req.Value)
	if err != nil {
		h.error(w, cellErrStatus(err), err.Error())
		return
	}
	h.json(w, http.StatusOK, map[string]interface{}{"code": 0, "msg": "已修改，正在同步到多维表格", "data": updated})
}

func (h *Handler) handleTaskCellRetry(w http.ResponseWriter, r *http.Request, taskID string) {
	if r.Method != http.MethodPost {
		h.error(w, http.StatusMethodNotAllowed, "Method not allowed")
		return
	}
	u := userFrom(r)
	if u == nil {
		h.error(w, http.StatusUnauthorized, "请先登录")
		return
	}
	var req struct {
		Field string `json:"field"`
	}
	_ = json.NewDecoder(r.Body).Decode(&req)
	n, err := h.svc.RetryTaskCells(service.ActorFromUser(u), u.Role == model.RoleAdmin, taskID, req.Field)
	if err != nil {
		h.error(w, cellErrStatus(err), err.Error())
		return
	}
	h.json(w, http.StatusOK, map[string]interface{}{"code": 0, "msg": "已重新排队同步", "data": map[string]interface{}{"retried": n}})
}

// handleCellSync 各开发项里单元格的回写状态（页面画行尾同步图标用）
func (h *Handler) handleCellSync(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		h.error(w, http.StatusMethodNotAllowed, "Method not allowed")
		return
	}
	h.json(w, http.StatusOK, map[string]interface{}{"code": 0, "data": h.svc.CellSyncStates()})
}

// handleConversationSend 文字 + 附件合并发送（multipart：content 文本字段、file 可多个）。
// 图片 ≤10MB，文件 ≤20MB；总量上限 100MB。
func (h *Handler) handleConversationSend(w http.ResponseWriter, r *http.Request, convID string) {
	if r.Method != http.MethodPost {
		h.error(w, http.StatusMethodNotAllowed, "Method not allowed")
		return
	}
	if h.svc.GetConversation(convID) == nil {
		h.error(w, http.StatusNotFound, "会话不存在")
		return
	}
	const maxTotal = 100 << 20
	r.Body = http.MaxBytesReader(w, r.Body, maxTotal)
	if err := r.ParseMultipartForm(32 << 20); err != nil {
		h.error(w, http.StatusBadRequest, "读取上传内容失败（总量可能超过 100MB）: "+err.Error())
		return
	}
	if r.MultipartForm != nil {
		defer r.MultipartForm.RemoveAll()
	}
	var files []service.UploadFile
	if r.MultipartForm != nil {
		for _, hdr := range r.MultipartForm.File["file"] {
			f, err := hdr.Open()
			if err != nil {
				h.error(w, http.StatusBadRequest, "读取上传文件失败: "+err.Error())
				return
			}
			data, err := io.ReadAll(io.LimitReader(f, feishu.MaxUploadFileBytes+1))
			f.Close()
			if err != nil {
				h.error(w, http.StatusBadRequest, "读取上传文件失败: "+err.Error())
				return
			}
			files = append(files, service.UploadFile{Name: hdr.Filename, Data: data})
		}
	}
	var refs []service.RefLink
	if raw := r.FormValue("links"); raw != "" {
		if err := json.Unmarshal([]byte(raw), &refs); err != nil {
			h.error(w, http.StatusBadRequest, "链接参数解析失败")
			return
		}
	}
	userMsg, botMsg, err := h.svc.SendMixed(service.ActorFromUser(userFrom(r)), convID, r.FormValue("content"), files, refs)
	if err != nil {
		if errors.Is(err, feishu.ErrUploadTooLarge) {
			h.error(w, http.StatusRequestEntityTooLarge, err.Error())
			return
		}
		h.serviceError(w, http.StatusInternalServerError, "发送消息失败: ", err)
		return
	}
	h.json(w, http.StatusOK, map[string]interface{}{"code": 0, "data": map[string]interface{}{"user_msg": userMsg, "bot_msg": botMsg}})
}

// handleConversationTitle PUT /api/conversations/{id}/title {title}：设置自定义标题（空=恢复默认）
func (h *Handler) handleConversationTitle(w http.ResponseWriter, r *http.Request, convID string) {
	if r.Method != http.MethodPut {
		h.error(w, http.StatusMethodNotAllowed, "Method not allowed")
		return
	}
	var req struct {
		Title string `json:"title"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		h.error(w, http.StatusBadRequest, "参数解析失败: "+err.Error())
		return
	}
	t, err := h.svc.SetConversationTitle(convID, req.Title)
	if err != nil {
		h.error(w, http.StatusBadRequest, err.Error())
		return
	}
	h.json(w, http.StatusOK, map[string]interface{}{"code": 0, "data": map[string]string{"custom_title": t}})
}

// handleConversationPin PUT /api/conversations/{id}/pin {pinned}：置顶/取消（每人独立）
func (h *Handler) handleConversationPin(w http.ResponseWriter, r *http.Request, convID string) {
	if r.Method != http.MethodPut {
		h.error(w, http.StatusMethodNotAllowed, "Method not allowed")
		return
	}
	var req struct {
		Pinned bool `json:"pinned"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		h.error(w, http.StatusBadRequest, "参数解析失败: "+err.Error())
		return
	}
	if err := h.svc.SetConversationPin(service.ActorFromUser(userFrom(r)), convID, req.Pinned); err != nil {
		h.error(w, http.StatusBadRequest, err.Error())
		return
	}
	h.json(w, http.StatusOK, map[string]interface{}{"code": 0, "data": h.svc.GetConversationPins(service.ActorFromUser(userFrom(r)))})
}

// handleConversationPins GET /api/conversation-pins：当前用户的置顶表
func (h *Handler) handleConversationPins(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		h.error(w, http.StatusMethodNotAllowed, "Method not allowed")
		return
	}
	h.json(w, http.StatusOK, map[string]interface{}{"code": 0, "data": h.svc.GetConversationPins(service.ActorFromUser(userFrom(r)))})
}

// handleLinkTitles POST /api/link-titles {urls:[...]}：飞书链接 → 文档名（取不到的不返回）
func (h *Handler) handleLinkTitles(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		h.error(w, http.StatusMethodNotAllowed, "Method not allowed")
		return
	}
	var req struct {
		URLs []string `json:"urls"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		h.error(w, http.StatusBadRequest, "参数解析失败: "+err.Error())
		return
	}
	h.json(w, http.StatusOK, map[string]interface{}{"code": 0, "data": h.svc.ResolveLinkTitles(service.ActorFromUser(userFrom(r)), req.URLs)})
}

// handleWorkspaceBrowse GET /api/workspace/browse?source=drive|wiki&space=&parent=&page=
func (h *Handler) handleWorkspaceBrowse(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		h.error(w, http.StatusMethodNotAllowed, "Method not allowed")
		return
	}
	q := r.URL.Query()
	refresh := q.Get("refresh") == "true"
	if refresh {
		_ = http.NewResponseController(w).SetWriteDeadline(time.Now().Add(syncWriteTimeout))
	}
	page, loading, err := h.svc.BrowseCachedWorkspace(r.Context(), service.ActorFromUser(userFrom(r)), q.Get("source"), q.Get("space"), q.Get("parent"), q.Get("page"), refresh)
	if err != nil {
		if errors.Is(err, feishu.ErrDrivePermission) || feishu.IsPermissionError(err) {
			h.json(w, http.StatusOK, map[string]interface{}{"code": 1, "msg": err.Error(), "need_scope": true})
			return
		}
		h.serviceError(w, http.StatusInternalServerError, "读取目录失败: ", err)
		return
	}
	if loading {
		h.json(w, http.StatusAccepted, map[string]interface{}{"code": 0, "loading": true})
		return
	}
	h.json(w, http.StatusOK, map[string]interface{}{"code": 0, "data": page.Nodes, "next_page": page.Next, "updated_at": page.UpdatedAt})
}

// handleWorkspaceLinks GET ?scope= 列出我的关联；POST {scope, link} 新增关联
func (h *Handler) handleWorkspaceLinks(w http.ResponseWriter, r *http.Request) {
	actor := service.ActorFromUser(userFrom(r))
	switch r.Method {
	case http.MethodGet:
		projID := r.URL.Query().Get("project_id")
		scope := r.URL.Query().Get("scope")
		var list []model.WorkspaceLink
		var err error
		if h.project != nil {
			if projID != "" && projID != h.project.ID {
				h.error(w, http.StatusNotFound, "项目不存在")
				return
			}
			projID = h.project.ID
		}
		if projID != "" {
			if projID != "default" && h.project == nil {
				h.error(w, http.StatusNotFound, "项目不存在")
				return
			}
			list, err = h.svc.GetMergedWorkspaceLinks(actor, projID, scope)
		} else {
			list, err = h.svc.GetWorkspaceLinks(actor, scope)
		}
		if err != nil {
			h.error(w, http.StatusBadRequest, err.Error())
			return
		}
		h.json(w, http.StatusOK, map[string]interface{}{"code": 0, "data": list})
	case http.MethodPost:
		var req struct {
			Scope string              `json:"scope"`
			Link  model.WorkspaceLink `json:"link"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			h.error(w, http.StatusBadRequest, "参数解析失败: "+err.Error())
			return
		}
		l, err := h.svc.AddWorkspaceLink(actor, req.Scope, req.Link)
		if err != nil {
			h.error(w, http.StatusBadRequest, err.Error())
			return
		}
		h.json(w, http.StatusOK, map[string]interface{}{"code": 0, "data": l})
	default:
		h.error(w, http.StatusMethodNotAllowed, "Method not allowed")
	}
}

// handleWorkspaceLinkRemove POST {scope, id}：取消关联
func (h *Handler) handleWorkspaceLinkRemove(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		h.error(w, http.StatusMethodNotAllowed, "Method not allowed")
		return
	}
	var req struct {
		Scope string `json:"scope"`
		ID    string `json:"id"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		h.error(w, http.StatusBadRequest, "参数解析失败: "+err.Error())
		return
	}
	if err := h.svc.RemoveWorkspaceLink(service.ActorFromUser(userFrom(r)), req.Scope, req.ID); err != nil {
		h.error(w, http.StatusBadRequest, err.Error())
		return
	}
	h.json(w, http.StatusOK, map[string]interface{}{"code": 0})
}

// handleWorkspaceCopy POST /api/workspace/copy：把会话里的文件复制一份到工作区的云盘文件夹
func (h *Handler) handleWorkspaceCopy(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		h.error(w, http.StatusMethodNotAllowed, "Method not allowed")
		return
	}
	var req service.CopyToWorkspaceReq
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		h.error(w, http.StatusBadRequest, "参数解析失败: "+err.Error())
		return
	}
	name, u, err := h.svc.CopyToWorkspace(service.ActorFromUser(userFrom(r)), req)
	if err != nil {
		if errors.Is(err, feishu.ErrDrivePermission) {
			h.json(w, http.StatusOK, map[string]interface{}{"code": 1, "msg": err.Error(), "need_scope": true})
			return
		}
		if errors.Is(err, feishu.ErrUploadTooLarge) {
			h.error(w, http.StatusRequestEntityTooLarge, err.Error())
			return
		}
		h.serviceError(w, http.StatusInternalServerError, "复制失败: ", err)
		return
	}
	h.json(w, http.StatusOK, map[string]interface{}{"code": 0, "data": map[string]string{"name": name, "url": u}})
}
