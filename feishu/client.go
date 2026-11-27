package feishu

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/rand/v2"
	"mime/multipart"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"ibpc-workbench/config"
	"ibpc-workbench/internal/netproxy"
	"ibpc-workbench/model"
)

// ErrUserAuthExpired 个人授权已失效（access_token 过期且无法刷新），需要用户重新授权
var ErrUserAuthExpired = errors.New("飞书个人授权已过期，请在「个人配置 → 飞书个人身份授权」重新授权")

// ErrUserAuthRequired 尚未完成个人授权：群消息、话题回复、云文档等操作只允许以开发者本人身份进行，不使用应用身份兜底
var ErrUserAuthRequired = errors.New("请先在「个人配置」完成飞书个人授权（消息将以你本人身份发送）")

const (
	// refreshFailCooldown 刷新失败后的冷却时间，冷却期内不再请求飞书刷新，避免轮询风暴
	refreshFailCooldown = 60 * time.Second
	// userTokenSkew 用户令牌提前视为过期的余量
	userTokenSkew = 30 * time.Second
	// keepAliveAccessWindow access_token 剩余有效期低于该值时由 KeepUserAuthFresh 主动刷新
	keepAliveAccessWindow = 20 * time.Minute
	// keepAliveRefreshWindow refresh_token 剩余有效期低于该值时由 KeepUserAuthFresh 主动刷新（换取新的 refresh_token）
	keepAliveRefreshWindow = 48 * time.Hour
	// userAuthMaxLifetime 飞书用户授权自首次授权起最长有效期，满期后必须重新授权
	userAuthMaxLifetime = 365 * 24 * time.Hour
)

type Client struct {
	cfg        *config.AppConfig
	httpClient *http.Client
	proxyFunc  *atomic.Pointer[netproxy.Func]

	tokenMu     sync.RWMutex
	tenantToken string
	tokenExpiry time.Time

	// userAuthMu 保护 userAuth 及其下方的刷新状态字段；userAuth 只做整体替换，不原地修改
	userAuthMu      sync.RWMutex
	userAuth        *model.FeishuUserAuth
	refreshFailures map[string]userRefreshFailure
	persistHook     func(*model.FeishuUserAuth)

	// refreshMu 串行化 user_access_token 刷新
	refreshMu sync.Mutex
}

type userRefreshFailure struct {
	at           time.Time
	err          error
	accessToken  string
	refreshToken string
	authorizedAt time.Time
}

func userAuthKey(a *model.FeishuUserAuth) string {
	if a == nil {
		return ""
	}
	if a.OpenID != "" {
		return a.OpenID
	}
	return "legacy"
}

// Caller holds userAuthMu.
func (c *Client) refreshFailure(a *model.FeishuUserAuth) userRefreshFailure {
	failure := c.refreshFailures[userAuthKey(a)]
	if a != nil && failure.accessToken == a.AccessToken && failure.refreshToken == a.RefreshToken &&
		failure.authorizedAt.Equal(a.AuthorizedAt) {
		return failure
	}
	return userRefreshFailure{}
}

func NewClient(cfg *config.AppConfig) *Client {
	proxyFunc := new(atomic.Pointer[netproxy.Func])
	transport := netproxy.NewTransport()
	transport.Proxy = netproxy.Func(func(req *http.Request) (*url.URL, error) {
		if fn := proxyFunc.Load(); fn != nil {
			return (*fn)(req)
		}
		return http.ProxyFromEnvironment(req)
	}).Track
	return &Client{
		cfg:             cfg,
		proxyFunc:       proxyFunc,
		refreshFailures: make(map[string]userRefreshFailure),
		httpClient: &http.Client{
			Timeout:   60 * time.Second,
			Transport: netproxy.DefaultOverride{Transport: transport},
		},
	}
}

// SetProxyFunc updates proxy routing for this client and its actor clones.
func (c *Client) SetProxyFunc(fn func(*http.Request) (*url.URL, error)) {
	if fn == nil {
		c.proxyFunc.Store(nil)
		return
	}
	proxy := netproxy.Func(fn)
	c.proxyFunc.Store(&proxy)
}

type tokenResp struct {
	Code              int    `json:"code"`
	Msg               string `json:"msg"`
	TenantAccessToken string `json:"tenant_access_token"`
	Expire            int    `json:"expire"`
}

// apiError 飞书接口返回的 HTTP 异常（携带 HTTP 状态码与飞书业务 code）
type apiError struct {
	HTTPStatus int
	Code       int
	Msg        string
}

func (e *apiError) Error() string {
	return fmt.Sprintf("飞书 API 返回错误 [HTTP %d, code=%d]: %s", e.HTTPStatus, e.Code, e.Msg)
}

// IsPermissionError reports a permission failure returned by Feishu.
func IsPermissionError(err error) bool {
	var apiErr *apiError
	return errors.As(err, &apiErr) && apiErr.HTTPStatus == http.StatusForbidden
}

// IsMissingScopeError reports that the Feishu app or user OAuth token lacks the requested API scope (e.g. code 99991679).
func IsMissingScopeError(err error) bool {
	if err == nil {
		return false
	}
	var apiErr *apiError
	if errors.As(err, &apiErr) && apiErr.Code == 99991679 {
		return true
	}
	lower := strings.ToLower(err.Error())
	return strings.Contains(lower, "99991679") ||
		strings.Contains(lower, "action_privilege_required") ||
		strings.Contains(lower, "scope required") ||
		strings.Contains(err.Error(), "应用未获取所需的用户授权")
}

// IsBitableNotFound identifies resource access hidden behind a Feishu 404.
// Such responses are never treated as transient network failures.
func IsBitableNotFound(err error) bool {
	var apiErr *apiError
	if errors.As(err, &apiErr) {
		if apiErr.HTTPStatus == http.StatusNotFound {
			return true
		}
		return apiErr.Code >= 1254040 && apiErr.Code <= 1254049
	}
	return false
}

// tokenInvalidCodes 飞书判定访问令牌无效/过期的业务错误码
// 99991677: token 已过期；99991668: token 无效；
// 99991663 / 99991661: 令牌无效或缺失/格式错误（待核实具体含义，按令牌失效处理）
var tokenInvalidCodes = map[int]bool{
	99991677: true,
	99991668: true,
	99991663: true,
	99991661: true,
}

// isTokenInvalidErr 判断错误是否为访问令牌失效（HTTP 401 或令牌失效业务码）
func isTokenInvalidErr(err error) bool {
	var ae *apiError
	if errors.As(err, &ae) {
		return ae.HTTPStatus == http.StatusUnauthorized || tokenInvalidCodes[ae.Code]
	}
	return false
}

// bodyTokenInvalid 解析 HTTP 2xx 响应体中的 code，判断是否为令牌失效
func bodyTokenInvalid(respData []byte) bool {
	var r struct {
		Code int `json:"code"`
	}
	if json.Unmarshal(respData, &r) != nil {
		return false
	}
	return tokenInvalidCodes[r.Code]
}

// GetTenantAccessToken 获取企业自建应用访问凭据（自动缓存与续期）
func (c *Client) GetTenantAccessToken() (string, error) {
	snapshot := c.cfg.Snapshot()
	c.tokenMu.RLock()
	if c.tenantToken != "" && time.Now().Before(c.tokenExpiry) {
		token := c.tenantToken
		c.tokenMu.RUnlock()
		return token, nil
	}
	c.tokenMu.RUnlock()

	c.tokenMu.Lock()
	defer c.tokenMu.Unlock()

	// 双重检查
	if c.tenantToken != "" && time.Now().Before(c.tokenExpiry) {
		return c.tenantToken, nil
	}

	appID := snapshot.Feishu.AppID
	appSecret := snapshot.Feishu.AppSecret
	if appID == "" || appSecret == "" {
		return "", fmt.Errorf("飞书 app_id 或 app_secret 未配置")
	}

	url := fmt.Sprintf("%s/open-apis/auth/v3/tenant_access_token/internal", snapshot.Feishu.BaseURL)
	reqBody := map[string]string{
		"app_id":     appID,
		"app_secret": appSecret,
	}
	bodyBytes, _ := json.Marshal(reqBody)

	req, err := http.NewRequest(http.MethodPost, url, bytes.NewReader(bodyBytes))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/json; charset=utf-8")

	req, redact := netproxy.Track(req)
	resp, err := c.httpClient.Do(req)
	if err != nil {
		return "", fmt.Errorf("请求飞书获取 token 网络错误: %w", err)
	}
	defer resp.Body.Close()

	respBytes, err := io.ReadAll(resp.Body)
	if err != nil {
		return "", fmt.Errorf("读取飞书 token 响应失败: %w", err)
	}

	var tr tokenResp
	if err := json.Unmarshal(respBytes, &tr); err != nil {
		return "", fmt.Errorf("解析飞书 token 响应失败 (HTTP %d): %w", resp.StatusCode, err)
	}

	if tr.Code != 0 {
		return "", fmt.Errorf("获取飞书 token 失败 [code=%d]: %s", tr.Code, redact(tr.Msg))
	}

	c.tenantToken = tr.TenantAccessToken
	// 提前 5 分钟过期以保证平滑过渡
	expireSeconds := tr.Expire - 300
	if expireSeconds <= 0 {
		expireSeconds = tr.Expire / 2
	}
	c.tokenExpiry = time.Now().Add(time.Duration(expireSeconds) * time.Second)

	return c.tenantToken, nil
}

func cloneUserAuth(a *model.FeishuUserAuth) *model.FeishuUserAuth {
	if a == nil {
		return nil
	}
	cp := *a
	return &cp
}

// hasUserAuth 是否存在可用于个人身份的授权（有 access_token 或可刷新的 refresh_token）
func hasUserAuth(a *model.FeishuUserAuth) bool {
	return a != nil && (a.AccessToken != "" || a.RefreshToken != "")
}

// userTokenFresh access_token 是否仍在有效期内（未设置过期时间视为有效，交由远端判定）
func userTokenFresh(a *model.FeishuUserAuth, now time.Time) bool {
	if a == nil || a.AccessToken == "" {
		return false
	}
	return a.ExpiresAt.IsZero() || now.Before(a.ExpiresAt.Add(-userTokenSkew))
}

// SetUserAuth 设置当前个人用户身份授权（保存副本；nil 表示清除授权）
func (c *Client) SetUserAuth(auth *model.FeishuUserAuth) {
	c.userAuthMu.Lock()
	defer c.userAuthMu.Unlock()
	c.userAuth = cloneUserAuth(auth)
	if auth != nil && c.refreshFailure(auth).at.IsZero() {
		delete(c.refreshFailures, userAuthKey(auth))
	}
}

// GetUserAuth 获取当前个人用户身份授权的副本（未授权时返回 nil）
func (c *Client) GetUserAuth() *model.FeishuUserAuth {
	c.userAuthMu.RLock()
	defer c.userAuthMu.RUnlock()
	return cloneUserAuth(c.userAuth)
}

// SetAuthPersistHook 注册用户授权内部更新（如令牌刷新成功）后的持久化回调，回调参数为副本
func (c *Client) SetAuthPersistHook(fn func(*model.FeishuUserAuth)) {
	c.userAuthMu.Lock()
	defer c.userAuthMu.Unlock()
	c.persistHook = fn
}

// CloneForActor returns an isolated per-user client sharing cfg, httpClient, and the persistHook with c
// so concurrent per-user API calls do not block behind a global user-token lock.
func (c *Client) CloneForActor(auth *model.FeishuUserAuth) *Client {
	c.userAuthMu.RLock()
	hook := c.persistHook
	c.userAuthMu.RUnlock()
	return &Client{
		cfg:             c.cfg,
		httpClient:      c.httpClient,
		proxyFunc:       c.proxyFunc,
		userAuth:        cloneUserAuth(auth),
		refreshFailures: make(map[string]userRefreshFailure),
		persistHook:     hook,
	}
}

// UserAuthNeedsReauth 存在用户授权，但 access_token 已失效且无法刷新时返回 true
func (c *Client) UserAuthNeedsReauth() bool {
	return c.AuthInfo().NeedReauth
}

// needsReauthLocked 判定是否需要重新授权（调用方须持有 userAuthMu 读锁或写锁）
func needsReauthLocked(a *model.FeishuUserAuth, broken bool, now time.Time) bool {
	if !hasUserAuth(a) {
		return false
	}
	if broken || userGrantExpired(a, now) {
		return true
	}
	if userTokenFresh(a, now) {
		return false
	}
	if a.RefreshToken == "" {
		return true
	}
	if !a.RefreshExpireAt.IsZero() && now.After(a.RefreshExpireAt) {
		return true
	}
	return false
}

func userGrantExpired(a *model.FeishuUserAuth, now time.Time) bool {
	return a != nil && (a.AuthType == "oauth" || a.RefreshToken != "") &&
		!a.AuthorizedAt.IsZero() && !now.Before(a.AuthorizedAt.Add(userAuthMaxLifetime))
}

// AuthInfo 个人授权有效期概览（供「个人配置」页展示与续期提醒）
type AuthInfo struct {
	HasAuth          bool      `json:"has_auth"`
	NeedReauth       bool      `json:"need_reauth"`
	AccessExpiresAt  time.Time `json:"access_expires_at"`
	RefreshExpiresAt time.Time `json:"refresh_expires_at"`
	// ReauthDeadline 必须重新授权的最晚时间：OAuth 授权为首次授权时间 + 365 天；
	// 无 refresh_token（手动令牌）时等于 access_token 过期时间
	ReauthDeadline time.Time `json:"reauth_deadline"`
}

// AuthInfo 返回当前个人授权的有效期信息；无授权时 HasAuth=false
func (c *Client) AuthInfo() AuthInfo {
	c.userAuthMu.RLock()
	defer c.userAuthMu.RUnlock()
	return c.authInfoLocked(c.userAuth)
}

// AuthInfoFor 计算指定个人授权快照的当前状态，不依赖 client 上当前操作人切换状态。
func (c *Client) AuthInfoFor(a *model.FeishuUserAuth) AuthInfo {
	c.userAuthMu.RLock()
	defer c.userAuthMu.RUnlock()
	return c.authInfoLocked(a)
}

func (c *Client) authInfoLocked(a *model.FeishuUserAuth) AuthInfo {
	if !hasUserAuth(a) {
		return AuthInfo{}
	}
	now := time.Now()
	info := AuthInfo{
		HasAuth:          true,
		AccessExpiresAt:  a.ExpiresAt,
		RefreshExpiresAt: a.RefreshExpireAt,
	}
	switch {
	case !a.AuthorizedAt.IsZero() && (a.AuthType == "oauth" || a.RefreshToken != ""):
		info.ReauthDeadline = a.AuthorizedAt.Add(userAuthMaxLifetime)
	case a.RefreshToken == "":
		info.ReauthDeadline = a.ExpiresAt
	default:
		// 历史数据缺少首次授权时间：只能以 refresh_token 过期时间近似
		info.ReauthDeadline = a.RefreshExpireAt
	}
	info.NeedReauth = needsReauthLocked(a, !c.refreshFailure(a).at.IsZero(), now)
	return info
}

// KeepUserAuthFresh 后台保活：无授权直接返回 nil；access_token 剩余不足 20 分钟或 refresh_token 剩余不足 48 小时时
// 主动刷新（与按需刷新共用串行化与 60 秒失败冷却），成功后由 doRefresh 触发持久化回调。
func (c *Client) KeepUserAuthFresh() error {
	c.userAuthMu.RLock()
	a := c.userAuth
	c.userAuthMu.RUnlock()
	if !hasUserAuth(a) {
		return nil
	}

	now := time.Now()
	if userGrantExpired(a, now) {
		return ErrUserAuthExpired
	}
	accessSoon := a.AccessToken == "" || (!a.ExpiresAt.IsZero() && now.After(a.ExpiresAt.Add(-keepAliveAccessWindow)))
	refreshSoon := a.RefreshToken != "" && !a.RefreshExpireAt.IsZero() && now.After(a.RefreshExpireAt.Add(-keepAliveRefreshWindow))
	if !accessSoon && !refreshSoon {
		return nil
	}
	if a.RefreshToken == "" && userTokenFresh(a, now) {
		// 手动令牌无法续期，仍在有效期内则不打扰
		return nil
	}
	_, err := c.refreshUserAuth(a.AccessToken)
	return err
}

// currentIdentity 返回当前请求将使用的身份描述："user:<姓名>" 或 "app"
func (c *Client) currentIdentity() string {
	c.userAuthMu.RLock()
	defer c.userAuthMu.RUnlock()
	if hasUserAuth(c.userAuth) {
		name := c.userAuth.Name
		if name == "" {
			name = c.userAuth.OpenID
		}
		if name == "" {
			name = "未知用户"
		}
		return "user:" + name
	}
	return "app"
}

// recordRefreshFailure 记录刷新失败（用于冷却与 need_reauth 判定）
func (c *Client) recordRefreshFailure(base *model.FeishuUserAuth, err error) {
	c.userAuthMu.Lock()
	defer c.userAuthMu.Unlock()
	if base == nil || c.userAuth != base {
		// 授权已被替换（例如用户刚重新授权），不污染新授权的状态
		return
	}
	c.refreshFailures[userAuthKey(base)] = userRefreshFailure{
		at: time.Now(), err: err, accessToken: base.AccessToken,
		refreshToken: base.RefreshToken, authorizedAt: base.AuthorizedAt,
	}
}

// refreshUserAuth 串行化刷新用户令牌。staleAccess 为调用方认为已失效的 access_token：
// 拿到锁后若当前令牌已不同且仍有效（已被他人刷新），直接返回当前授权。
func (c *Client) refreshUserAuth(staleAccess string) (*model.FeishuUserAuth, error) {
	c.refreshMu.Lock()
	defer c.refreshMu.Unlock()

	c.userAuthMu.RLock()
	cur := c.userAuth
	failure := c.refreshFailure(cur)
	c.userAuthMu.RUnlock()

	if !hasUserAuth(cur) {
		return nil, fmt.Errorf("%w: 当前无个人授权", ErrUserAuthExpired)
	}

	now := time.Now()
	if userGrantExpired(cur, now) {
		return nil, ErrUserAuthExpired
	}
	// double-check：已被其他协程刷新
	if cur.AccessToken != staleAccess && userTokenFresh(cur, now) {
		return cloneUserAuth(cur), nil
	}

	// 冷却期内不重复请求
	if !failure.at.IsZero() && now.Sub(failure.at) < refreshFailCooldown {
		if failure.err != nil {
			return nil, fmt.Errorf("%w（刷新失败冷却中）: %w", ErrUserAuthExpired, failure.err)
		}
		return nil, fmt.Errorf("%w（刷新失败冷却中）", ErrUserAuthExpired)
	}

	if cur.RefreshToken == "" {
		err := errors.New("无 refresh_token（手动令牌或未授予 offline_access），无法自动续期")
		c.recordRefreshFailure(cur, err)
		return nil, fmt.Errorf("%w: %w", ErrUserAuthExpired, err)
	}
	if !cur.RefreshExpireAt.IsZero() && now.After(cur.RefreshExpireAt) {
		err := errors.New("refresh_token 已过期")
		c.recordRefreshFailure(cur, err)
		return nil, fmt.Errorf("%w: %w", ErrUserAuthExpired, err)
	}

	newAuth, err := c.doRefresh(cur, cur.RefreshToken)
	if err != nil {
		c.recordRefreshFailure(cur, err)
		return nil, fmt.Errorf("%w: %w", ErrUserAuthExpired, err)
	}
	return newAuth, nil
}

// userToken 获取当前用户令牌（必要时刷新）。ok=false 表示无用户授权，应使用应用身份。
func (c *Client) userToken() (token string, ok bool, err error) {
	c.userAuthMu.RLock()
	a := c.userAuth
	var access string
	var fresh, expired bool
	if hasUserAuth(a) {
		ok = true
		access = a.AccessToken
		now := time.Now()
		expired = userGrantExpired(a, now)
		fresh = userTokenFresh(a, now) && c.refreshFailure(a).at.IsZero()
	}
	c.userAuthMu.RUnlock()

	if !ok {
		return "", false, nil
	}
	if expired {
		return "", true, ErrUserAuthExpired
	}
	if fresh {
		return access, true, nil
	}
	refreshed, err := c.refreshUserAuth(access)
	if err != nil {
		return "", true, err
	}
	return refreshed.AccessToken, true, nil
}

// GetEffectiveToken 有个人授权时返回 user_access_token（过期自动刷新，刷新失败返回 ErrUserAuthExpired，不降级）；
// 无个人授权时返回应用身份 tenant_access_token
func (c *Client) GetEffectiveToken() (string, error) {
	token, isUser, err := c.userToken()
	if err != nil {
		return "", err
	}
	if isUser {
		return token, nil
	}
	return c.GetTenantAccessToken()
}

// DoRequest 发送通用的带认证飞书 API 请求：有个人授权用个人身份（失效时刷新后重试一次，刷新失败返回 ErrUserAuthExpired），
// 无个人授权用应用身份。不会在个人令牌失败后静默降级为应用身份。
func (c *Client) DoRequest(method, path string, body any) ([]byte, error) {
	token, isUser, err := c.userToken()
	if err != nil {
		return nil, err
	}
	if !isUser {
		return c.DoTenantRequest(method, path, body)
	}
	return c.doWithUserToken(method, path, body, token)
}

// DoUserRequest 只以开发者本人身份（user_access_token）发送请求：过期自动刷新，刷新失败返回 ErrUserAuthExpired；
// 未授权返回 ErrUserAuthRequired。绝不使用应用身份 tenant_access_token。
func (c *Client) DoUserRequest(method, path string, body any) ([]byte, error) {
	token, isUser, err := c.userToken()
	if err != nil {
		return nil, err
	}
	if !isUser {
		return nil, ErrUserAuthRequired
	}
	return c.doWithUserToken(method, path, body, token)
}

// doWithUserToken 以用户令牌发请求；令牌被飞书判定失效时强制刷新一次后重试
func (c *Client) doWithUserToken(method, path string, body any, token string) ([]byte, error) {
	respData, err := c.DoRequestWithToken(method, path, body, token)
	tokenInvalid := (err != nil && isTokenInvalidErr(err)) || (err == nil && bodyTokenInvalid(respData))
	if !tokenInvalid {
		return respData, err
	}

	// 令牌被飞书判定失效：强制刷新一次后重试
	refreshed, rErr := c.refreshUserAuth(token)
	if rErr != nil {
		return nil, rErr
	}
	respData, err = c.DoRequestWithToken(method, path, body, refreshed.AccessToken)
	if (err != nil && isTokenInvalidErr(err)) || (err == nil && bodyTokenInvalid(respData)) {
		c.userAuthMu.RLock()
		cur := c.userAuth
		c.userAuthMu.RUnlock()
		rejectErr := errors.New("刷新后的令牌仍被飞书拒绝")
		c.recordRefreshFailure(cur, rejectErr)
		return nil, fmt.Errorf("%w: %w", ErrUserAuthExpired, rejectErr)
	}
	return respData, err
}

// DoTenantRequest 强制以应用机器人身份发送请求 (tenant_access_token)
func (c *Client) DoTenantRequest(method, path string, body any) ([]byte, error) {
	token, err := c.GetTenantAccessToken()
	if err != nil {
		return nil, err
	}
	data, err := c.DoRequestWithToken(method, path, body, token)
	if !(isTokenInvalidErr(err) || (err == nil && bodyTokenInvalid(data))) {
		return data, err
	}
	c.tokenMu.Lock()
	if c.tenantToken == token {
		c.tenantToken = ""
		c.tokenExpiry = time.Time{}
	}
	c.tokenMu.Unlock()
	replacement, refreshErr := c.GetTenantAccessToken()
	if refreshErr != nil {
		return nil, refreshErr
	}
	return c.DoRequestWithToken(method, path, body, replacement)
}

// DoRequestWithToken 指定 Token 发送飞书 API 请求。
// 网络错误原样返回（带「网络」前缀）；HTTP >= 400 返回 *apiError（携带 HTTP 状态码与飞书 code），同时返回响应体。
func (c *Client) DoRequestWithToken(method, path string, body any, token string) ([]byte, error) {
	const maxRetries = 3
	for attempt := 0; ; attempt++ {
		data, err, retryAfter := c.requestWithToken(method, path, body, token)
		if attempt == maxRetries || !isRateLimited(data, err) {
			return data, err
		}
		delay := 200 * time.Millisecond << attempt
		delay += time.Duration(rand.Int64N(int64(delay / 2)))
		if retryAfter > delay {
			delay = retryAfter
		}
		if delay > 5*time.Second {
			return data, err
		}
		if err := c.waitRetry(delay); err != nil {
			return nil, err
		}
	}
}

func isRateLimited(data []byte, err error) bool {
	const frequencyLimit = 99991400
	var response *apiError
	if errors.As(err, &response) {
		return response.Code == frequencyLimit || (response.HTTPStatus == http.StatusTooManyRequests && response.Code != 99991403)
	}
	return err == nil && bytes.Contains(data, []byte("99991400")) && responseCode(data) == frequencyLimit
}

func responseCode(data []byte) int {
	var response struct {
		Code int `json:"code"`
	}
	if json.Unmarshal(data, &response) != nil {
		return 0
	}
	return response.Code
}

func (c *Client) requestWithToken(method, path string, body any, token string) ([]byte, error, time.Duration) {
	var bodyReader io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return nil, err, 0
		}
		bodyReader = bytes.NewReader(b)
	}

	url := fmt.Sprintf("%s%s", c.cfg.Snapshot().Feishu.BaseURL, path)
	req, err := http.NewRequest(method, url, bodyReader)
	if err != nil {
		return nil, err, 0
	}

	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	req.Header.Set("Content-Type", "application/json; charset=utf-8")

	req, redact := netproxy.Track(req)
	resp, err := c.httpClient.Do(req)
	if err != nil {
		return nil, &netError{err: err}, 0
	}
	defer resp.Body.Close()

	respData, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, &netError{err: err}, 0
	}

	var retryAfter time.Duration
	header := resp.Header.Get("Retry-After")
	if seconds, err := strconv.ParseInt(header, 10, 32); err == nil && seconds > 0 {
		retryAfter = time.Duration(seconds) * time.Second
	} else if at, err := http.ParseTime(header); err == nil {
		retryAfter = time.Until(at)
	}
	if resp.StatusCode >= 400 {
		ae := &apiError{HTTPStatus: resp.StatusCode}
		var r struct {
			Code             int    `json:"code"`
			Msg              string `json:"msg"`
			Error            string `json:"error"`
			ErrorDescription string `json:"error_description"`
		}
		if json.Unmarshal(respData, &r) == nil {
			ae.Code = r.Code
			ae.Msg = r.Msg
			if ae.Msg == "" {
				ae.Msg = r.ErrorDescription
			}
			if ae.Msg == "" {
				ae.Msg = r.Error
			}
		}
		if ae.Msg == "" {
			ae.Msg = truncateForLog(redact(string(respData)), 300)
		}
		ae.Msg = redact(ae.Msg)
		return []byte(redact(string(respData))), ae, retryAfter
	}

	return respData, nil, retryAfter
}

// netError 网络层错误（连接失败、超时、读取响应失败）
type netError struct {
	err error
}

func (e *netError) Error() string { return "网络异常: " + e.err.Error() }
func (e *netError) Unwrap() error { return e.err }

func truncateForLog(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n]) + "..."
}

// ErrResourceTooLarge 下载的消息资源超过大小上限
var ErrResourceTooLarge = errors.New("资源文件超过大小上限")

// DoUserRequestRaw 以开发者本人身份（user_access_token）发 GET 等无请求体的请求，返回原始二进制响应与 Content-Type，
// 用于下载消息中的图片/文件。响应体超过 maxBytes 返回 ErrResourceTooLarge；令牌失效时与 DoUserRequest 一样刷新后重试一次；
// 未授权返回 ErrUserAuthRequired，绝不使用应用身份。HTTP >= 400 或 2xx 但响应为 JSON 且 code != 0 时返回 *apiError。
func (c *Client) DoUserRequestRaw(method, path string, maxBytes int64) ([]byte, string, error) {
	token, isUser, err := c.userToken()
	if err != nil {
		return nil, "", err
	}
	if !isUser {
		return nil, "", ErrUserAuthRequired
	}
	data, ctype, err := c.doRawWithToken(method, path, token, maxBytes)
	if err == nil || !isTokenInvalidErr(err) {
		return data, ctype, err
	}
	// 令牌被飞书判定失效：强制刷新一次后重试
	refreshed, rErr := c.refreshUserAuth(token)
	if rErr != nil {
		return nil, "", rErr
	}
	data, ctype, err = c.doRawWithToken(method, path, refreshed.AccessToken, maxBytes)
	if err != nil && isTokenInvalidErr(err) {
		c.userAuthMu.RLock()
		cur := c.userAuth
		c.userAuthMu.RUnlock()
		rejectErr := errors.New("刷新后的令牌仍被飞书拒绝")
		c.recordRefreshFailure(cur, rejectErr)
		return nil, "", fmt.Errorf("%w: %w", ErrUserAuthExpired, rejectErr)
	}
	return data, ctype, err
}

// doRawWithToken 指定令牌发送无请求体的请求，读取至多 maxBytes 字节的二进制响应
func (c *Client) doRawWithToken(method, path, token string, maxBytes int64) ([]byte, string, error) {
	req, err := http.NewRequest(method, c.cfg.Snapshot().Feishu.BaseURL+path, nil)
	if err != nil {
		return nil, "", err
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	req, redact := netproxy.Track(req)
	resp, err := c.httpClient.Do(req)
	if err != nil {
		return nil, "", &netError{err: err}
	}
	defer resp.Body.Close()

	if maxBytes <= 0 {
		maxBytes = 20 << 20
	}
	if resp.ContentLength > maxBytes {
		return nil, "", ErrResourceTooLarge
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxBytes+1))
	if err != nil {
		return nil, "", &netError{err: err}
	}
	if int64(len(data)) > maxBytes {
		return nil, "", ErrResourceTooLarge
	}
	ctype := resp.Header.Get("Content-Type")

	// 错误响应（以及偶发的 2xx + JSON 错误体）：解析飞书 code/msg
	isJSON := strings.HasPrefix(strings.ToLower(strings.TrimSpace(ctype)), "application/json")
	if resp.StatusCode >= 400 || isJSON {
		var r struct {
			Code int    `json:"code"`
			Msg  string `json:"msg"`
		}
		parsed := json.Unmarshal(data, &r) == nil
		if resp.StatusCode >= 400 || (parsed && r.Code != 0) {
			ae := &apiError{HTTPStatus: resp.StatusCode, Code: r.Code, Msg: r.Msg}
			if ae.Msg == "" {
				ae.Msg = truncateForLog(redact(string(data)), 300)
			}
			ae.Msg = redact(ae.Msg)
			return nil, "", ae
		}
	}
	return data, ctype, nil
}

// DoUserMultipart 以开发者本人身份（user_access_token）发 multipart/form-data 上传请求（图片/文件上传），
// 令牌失效时与 DoUserRequest 一样刷新后重试一次；未授权返回 ErrUserAuthRequired，绝不使用应用身份。
func (c *Client) DoUserMultipart(path string, fields map[string]string, fileField, filename string, data []byte) ([]byte, error) {
	token, isUser, err := c.userToken()
	if err != nil {
		return nil, err
	}
	if !isUser {
		return nil, ErrUserAuthRequired
	}
	respData, err := c.multipartWithToken(path, fields, fileField, filename, data, token)
	tokenInvalid := (err != nil && isTokenInvalidErr(err)) || (err == nil && bodyTokenInvalid(respData))
	if !tokenInvalid {
		return respData, err
	}
	refreshed, rErr := c.refreshUserAuth(token)
	if rErr != nil {
		return nil, rErr
	}
	respData, err = c.multipartWithToken(path, fields, fileField, filename, data, refreshed.AccessToken)
	if (err != nil && isTokenInvalidErr(err)) || (err == nil && bodyTokenInvalid(respData)) {
		c.userAuthMu.RLock()
		cur := c.userAuth
		c.userAuthMu.RUnlock()
		rejectErr := errors.New("刷新后的令牌仍被飞书拒绝")
		c.recordRefreshFailure(cur, rejectErr)
		return nil, fmt.Errorf("%w: %w", ErrUserAuthExpired, rejectErr)
	}
	return respData, err
}

// DoTenantMultipart 以应用机器人身份 (tenant_access_token) 发送 multipart/form-data 请求；令牌失效时清空缓存并重试一次。
func (c *Client) DoTenantMultipart(path string, fields map[string]string, fileField, filename string, data []byte) ([]byte, error) {
	token, err := c.GetTenantAccessToken()
	if err != nil {
		return nil, err
	}
	respData, err := c.multipartWithToken(path, fields, fileField, filename, data, token)
	if !(isTokenInvalidErr(err) || (err == nil && bodyTokenInvalid(respData))) {
		return respData, err
	}
	c.tokenMu.Lock()
	if c.tenantToken == token {
		c.tenantToken = ""
		c.tokenExpiry = time.Time{}
	}
	c.tokenMu.Unlock()
	replacement, refreshErr := c.GetTenantAccessToken()
	if refreshErr != nil {
		return nil, refreshErr
	}
	return c.multipartWithToken(path, fields, fileField, filename, data, replacement)
}

func (c *Client) multipartWithToken(path string, fields map[string]string, fileField, filename string, data []byte, token string) ([]byte, error) {
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	for k, v := range fields {
		if err := mw.WriteField(k, v); err != nil {
			return nil, err
		}
	}
	fw, err := mw.CreateFormFile(fileField, filename)
	if err != nil {
		return nil, err
	}
	if _, err := fw.Write(data); err != nil {
		return nil, err
	}
	if err := mw.Close(); err != nil {
		return nil, err
	}
	req, err := http.NewRequest("POST", c.cfg.Snapshot().Feishu.BaseURL+path, &buf)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", mw.FormDataContentType())
	req, redact := netproxy.Track(req)
	resp, err := c.httpClient.Do(req)
	if err != nil {
		return nil, &netError{err: err}
	}
	defer resp.Body.Close()
	respData, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, &netError{err: err}
	}
	if resp.StatusCode >= 400 {
		ae := &apiError{HTTPStatus: resp.StatusCode}
		var r struct {
			Code int    `json:"code"`
			Msg  string `json:"msg"`
		}
		if json.Unmarshal(respData, &r) == nil {
			ae.Code, ae.Msg = r.Code, r.Msg
		}
		if ae.Msg == "" {
			ae.Msg = truncateForLog(redact(string(respData)), 300)
		}
		ae.Msg = redact(ae.Msg)
		return []byte(redact(string(respData))), ae
	}
	return respData, nil
}

// DoTenantRequestRaw downloads a bounded binary response with the application's token.
func (c *Client) DoTenantRequestRaw(method, path string, maxBytes int64) ([]byte, string, error) {
	token, err := c.GetTenantAccessToken()
	if err != nil {
		return nil, "", err
	}
	data, contentType, err := c.doRawWithToken(method, path, token, maxBytes)
	if !isTokenInvalidErr(err) {
		return data, contentType, err
	}
	c.tokenMu.Lock()
	if c.tenantToken == token {
		c.tenantToken = ""
		c.tokenExpiry = time.Time{}
	}
	c.tokenMu.Unlock()
	token, err = c.GetTenantAccessToken()
	if err != nil {
		return nil, "", err
	}
	return c.doRawWithToken(method, path, token, maxBytes)
}
