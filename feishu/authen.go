package feishu

import (
	"encoding/json"
	"fmt"
	"net/url"
	"strings"
	"time"

	"ibpc-workbench/model"
)

// oauthAuthorizeURL 飞书 v2 OAuth 官方授权端点
const oauthAuthorizeURL = "https://accounts.feishu.cn/open-apis/authen/v1/authorize"

// OAuthScopes 个人授权申请的全部 scope（空格分隔）：
// offline_access 换取 refresh_token 以便后台续期；bitable 读写开发清单；
// im:message + im:message.send_as_user 以本人身份发消息/回复话题；im:resource 上传聊天图片；
// im:message:readonly、im:chat:read 读群消息与群列表；
// docx:document 创建私密文档与写入块；docs:permission.setting:write_only 关闭私密文档的链接分享；
// wiki:wiki:readonly 解析知识库节点内的多维表格链接。
const OAuthScopes = "offline_access bitable:app bitable:app:readonly im:message im:message.send_as_user im:resource im:message:readonly im:chat:read im:chat.members:read contact:user.base:readonly docx:document docs:permission.setting:write_only wiki:wiki:readonly"

// DevDocOAuthScopes are requested only when a user enables private document updates.
const DevDocOAuthScopes = "drive:drive.metadata:readonly docs:permission.setting:read docs:permission.member:retrieve"

// WorkspaceOAuthScopes are requested when workspace Drive/Wiki write operations need extra OAuth grants.
const WorkspaceOAuthScopes = "drive:drive wiki:wiki"

// oauthTokenResp /open-apis/authen/v2/oauth/token 响应：v2 字段在根级，data.* 仅作兼容兜底
type oauthTokenResp struct {
	Code                  int    `json:"code"`
	Msg                   string `json:"msg"`
	AccessToken           string `json:"access_token"`
	TokenType             string `json:"token_type"`
	ExpiresIn             int    `json:"expires_in"`
	RefreshToken          string `json:"refresh_token"`
	RefreshTokenExpiresIn int    `json:"refresh_token_expires_in"`
	RefreshExpiresIn      int    `json:"refresh_expires_in"` // 旧字段名兜底
	Scope                 string `json:"scope"`
	Data                  struct {
		AccessToken           string `json:"access_token"`
		TokenType             string `json:"token_type"`
		ExpiresIn             int    `json:"expires_in"`
		RefreshToken          string `json:"refresh_token"`
		RefreshTokenExpiresIn int    `json:"refresh_token_expires_in"`
		RefreshExpiresIn      int    `json:"refresh_expires_in"`
		Scope                 string `json:"scope"`
	} `json:"data"`
	Error            string `json:"error"`
	ErrorDescription string `json:"error_description"`
}

// oauthToken 规整后的令牌信息
type oauthToken struct {
	AccessToken      string
	TokenType        string
	ExpiresIn        int
	RefreshToken     string
	RefreshExpiresIn int
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if v != "" {
			return v
		}
	}
	return ""
}

func firstPositive(vals ...int) int {
	for _, v := range vals {
		if v > 0 {
			return v
		}
	}
	return 0
}

// parseOAuthTokenResp 解析 v2 token 响应（先读根级，再兜底 data）。错误信息中不包含令牌原文。
func parseOAuthTokenResp(respBytes []byte) (*oauthToken, error) {
	var tr oauthTokenResp
	if err := json.Unmarshal(respBytes, &tr); err != nil {
		return nil, fmt.Errorf("解析 token 响应失败: %w", err)
	}
	if tr.Code != 0 || tr.Error != "" {
		return nil, fmt.Errorf("飞书返回授权错误 [code=%d]: %s", tr.Code, firstNonEmpty(tr.ErrorDescription, tr.Msg, tr.Error))
	}
	tok := &oauthToken{
		AccessToken:      firstNonEmpty(tr.AccessToken, tr.Data.AccessToken),
		TokenType:        firstNonEmpty(tr.TokenType, tr.Data.TokenType, "Bearer"),
		ExpiresIn:        firstPositive(tr.ExpiresIn, tr.Data.ExpiresIn),
		RefreshToken:     firstNonEmpty(tr.RefreshToken, tr.Data.RefreshToken),
		RefreshExpiresIn: firstPositive(tr.RefreshTokenExpiresIn, tr.Data.RefreshTokenExpiresIn, tr.RefreshExpiresIn, tr.Data.RefreshExpiresIn),
	}
	if tok.AccessToken == "" {
		return nil, fmt.Errorf("飞书授权响应中缺少 access_token")
	}
	if tok.ExpiresIn == 0 {
		tok.ExpiresIn = 7200
	}
	return tok, nil
}

type userInfoResp struct {
	Code int    `json:"code"`
	Msg  string `json:"msg"`
	Data struct {
		Name      string `json:"name"`
		EnName    string `json:"en_name"`
		AvatarURL string `json:"avatar_url"`
		OpenID    string `json:"open_id"`
		UnionID   string `json:"union_id"`
		Email     string `json:"email"`
		Mobile    string `json:"mobile"`
	} `json:"data"`
}

// GenerateOAuthURL 生成引导用户授权的飞书网页授权登录 URL
func (c *Client) GenerateOAuthURL(redirectURI, state string) string {
	return c.generateOAuthURL(redirectURI, state, OAuthScopes)
}

func (c *Client) GenerateDevDocOAuthURL(redirectURI, state string) string {
	return c.generateOAuthURL(redirectURI, state, OAuthScopes+" "+DevDocOAuthScopes)
}

func (c *Client) GenerateWorkspaceOAuthURL(redirectURI, state string, includeDevDoc bool) string {
	scopes := OAuthScopes + " " + WorkspaceOAuthScopes
	if includeDevDoc {
		scopes += " " + DevDocOAuthScopes
	}
	return c.generateOAuthURL(redirectURI, state, scopes)
}

func (c *Client) generateOAuthURL(redirectURI, state, scopes string) string {
	appID := c.cfg.Snapshot().Feishu.AppID
	if state == "" {
		state = fmt.Sprintf("st_%d", time.Now().Unix())
	}
	return fmt.Sprintf("%s?client_id=%s&redirect_uri=%s&response_type=code&scope=%s&state=%s",
		oauthAuthorizeURL,
		url.QueryEscape(appID),
		url.QueryEscape(redirectURI),
		// scope 以空格分隔，按官方示例编码为 %20（而非表单编码的 +）
		strings.ReplaceAll(url.QueryEscape(scopes), "+", "%20"),
		url.QueryEscape(state),
	)
}

// ExchangeOAuthCode 使用用户授权返回的 code 换取 user_access_token 并获取用户信息
func (c *Client) ExchangeOAuthCode(code, redirectURI string) (*model.FeishuUserAuth, error) {
	snapshot := c.cfg.Snapshot()
	appID := snapshot.Feishu.AppID
	appSecret := snapshot.Feishu.AppSecret
	if appID == "" || appSecret == "" {
		return nil, fmt.Errorf("未配置飞书 app_id 或 app_secret")
	}

	payload := map[string]string{
		"grant_type":    "authorization_code",
		"client_id":     appID,
		"client_secret": appSecret,
		"code":          code,
		"redirect_uri":  redirectURI,
	}

	respBytes, err := c.DoRequestWithToken("POST", "/open-apis/authen/v2/oauth/token", payload, "")
	if err != nil {
		return nil, fmt.Errorf("换取 user_access_token 失败: %w", err)
	}

	tok, err := parseOAuthTokenResp(respBytes)
	if err != nil {
		return nil, err
	}

	now := time.Now()
	userAuth := &model.FeishuUserAuth{
		AccessToken:  tok.AccessToken,
		TokenType:    tok.TokenType,
		ExpiresIn:    tok.ExpiresIn,
		ExpiresAt:    now.Add(time.Duration(tok.ExpiresIn) * time.Second),
		RefreshToken: tok.RefreshToken,
		AuthType:     "oauth",
		AuthorizedAt: now,
		Name:         snapshot.Bitable.CurrentUser,
	}
	if tok.RefreshToken != "" && tok.RefreshExpiresIn > 0 {
		userAuth.RefreshExpireAt = now.Add(time.Duration(tok.RefreshExpiresIn) * time.Second)
	}

	// 调取用户信息以完善画像
	userInfo, err := c.FetchUserInfo(tok.AccessToken)
	if err == nil && userInfo != nil {
		if userInfo.Name != "" {
			userAuth.Name = userInfo.Name
		}
		userAuth.EnName = userInfo.EnName
		userAuth.AvatarURL = userInfo.AvatarURL
		userAuth.OpenID = userInfo.OpenID
		userAuth.UnionID = userInfo.UnionID
		userAuth.Email = userInfo.Email
		userAuth.Mobile = userInfo.Mobile
	}

	c.SetUserAuth(userAuth)
	return cloneUserAuth(userAuth), nil
}

// RefreshUserToken 使用 refresh_token 刷新 user_access_token（与自动刷新串行），成功后替换当前授权并触发持久化回调
func (c *Client) RefreshUserToken(refreshToken string) (*model.FeishuUserAuth, error) {
	if strings.TrimSpace(refreshToken) == "" {
		return nil, fmt.Errorf("%w: refresh_token 为空", ErrUserAuthExpired)
	}
	c.refreshMu.Lock()
	defer c.refreshMu.Unlock()

	c.userAuthMu.RLock()
	base := c.userAuth
	c.userAuthMu.RUnlock()

	newAuth, err := c.doRefresh(base, refreshToken)
	if err != nil {
		c.recordRefreshFailure(base, err)
		return nil, err
	}
	return newAuth, nil
}

// doRefresh 调用 v2 token 接口刷新令牌；调用方须持有 refreshMu。
// 以 base 为模板构造新对象，仅当当前授权仍为 base 时整体替换 c.userAuth，成功后以副本调用持久化回调。
func (c *Client) doRefresh(base *model.FeishuUserAuth, refreshToken string) (*model.FeishuUserAuth, error) {
	if userGrantExpired(base, time.Now()) {
		return nil, ErrUserAuthExpired
	}
	snapshot := c.cfg.Snapshot()
	appID := snapshot.Feishu.AppID
	appSecret := snapshot.Feishu.AppSecret
	if appID == "" || appSecret == "" {
		return nil, fmt.Errorf("未配置飞书 app_id 或 app_secret")
	}

	payload := map[string]string{
		"grant_type":    "refresh_token",
		"client_id":     appID,
		"client_secret": appSecret,
		"refresh_token": refreshToken,
	}

	respBytes, err := c.DoRequestWithToken("POST", "/open-apis/authen/v2/oauth/token", payload, "")
	if err != nil {
		return nil, fmt.Errorf("刷新 user_access_token 失败: %w", err)
	}
	tok, err := parseOAuthTokenResp(respBytes)
	if err != nil {
		return nil, fmt.Errorf("刷新 user_access_token 失败: %w", err)
	}

	now := time.Now()
	newAuth := &model.FeishuUserAuth{}
	if base != nil {
		*newAuth = *base
	}
	newAuth.AccessToken = tok.AccessToken
	newAuth.TokenType = tok.TokenType
	newAuth.ExpiresIn = tok.ExpiresIn
	newAuth.ExpiresAt = now.Add(time.Duration(tok.ExpiresIn) * time.Second)
	// v2 的 refresh_token 为一次性：旧值已失效，必须用新值覆盖
	newAuth.RefreshToken = tok.RefreshToken
	newAuth.RefreshExpireAt = time.Time{}
	if tok.RefreshToken != "" && tok.RefreshExpiresIn > 0 {
		newAuth.RefreshExpireAt = now.Add(time.Duration(tok.RefreshExpiresIn) * time.Second)
	}

	c.userAuthMu.Lock()
	replaced := c.userAuth == base
	if replaced {
		c.userAuth = newAuth
		delete(c.refreshFailures, userAuthKey(base))
	}
	hook := c.persistHook
	c.userAuthMu.Unlock()

	if replaced && hook != nil {
		hook(cloneUserAuth(newAuth))
	}
	return cloneUserAuth(newAuth), nil
}

// FetchUserInfo 获取指定 user_access_token 对应的用户画像
func (c *Client) FetchUserInfo(userToken string) (*model.FeishuUserAuth, error) {
	respBytes, err := c.DoRequestWithToken("GET", "/open-apis/authen/v1/user_info", nil, userToken)
	if err != nil {
		return nil, err
	}

	var ur userInfoResp
	if err := json.Unmarshal(respBytes, &ur); err != nil {
		return nil, err
	}

	if ur.Code != 0 {
		return nil, fmt.Errorf("获取用户信息失败 [code=%d]: %s", ur.Code, ur.Msg)
	}

	return &model.FeishuUserAuth{
		Name:      ur.Data.Name,
		EnName:    ur.Data.EnName,
		AvatarURL: ur.Data.AvatarURL,
		OpenID:    ur.Data.OpenID,
		UnionID:   ur.Data.UnionID,
		Email:     ur.Data.Email,
		Mobile:    ur.Data.Mobile,
	}, nil
}

// VerifyManualToken 校验用户直接粘贴的个人 user_access_token 并拉取用户信息；校验失败返回错误且不保存
func (c *Client) VerifyManualToken(token string) (*model.FeishuUserAuth, error) {
	token = strings.TrimSpace(token)
	if token == "" {
		return nil, fmt.Errorf("访问凭据不能为空")
	}

	userInfo, err := c.FetchUserInfo(token)
	if err != nil {
		return nil, fmt.Errorf("校验 user_access_token 失败（令牌无效或已过期）: %w", err)
	}
	if userInfo == nil {
		return nil, fmt.Errorf("校验 user_access_token 失败：未返回用户信息")
	}

	now := time.Now()
	auth := &model.FeishuUserAuth{
		AccessToken:  token,
		TokenType:    "Bearer",
		ExpiresIn:    7200,
		ExpiresAt:    now.Add(2 * time.Hour),
		Name:         c.cfg.Snapshot().Bitable.CurrentUser,
		AuthType:     "manual",
		AuthorizedAt: now,
		OpenID:       userInfo.OpenID,
		UnionID:      userInfo.UnionID,
		EnName:       userInfo.EnName,
		AvatarURL:    userInfo.AvatarURL,
		Email:        userInfo.Email,
		Mobile:       userInfo.Mobile,
	}
	if userInfo.Name != "" {
		auth.Name = userInfo.Name
	}

	c.SetUserAuth(auth)
	return cloneUserAuth(auth), nil
}
