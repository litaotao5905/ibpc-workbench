package feishu

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"log"
	"net/url"
	"strings"
	"time"

	"ibpc-workbench/config"
	"ibpc-workbench/model"
)

type DriveSecureService struct {
	client *Client
	cfg    *config.AppConfig
}

func NewDriveSecureService(client *Client, cfg *config.AppConfig) *DriveSecureService {
	return &DriveSecureService{
		client: client,
		cfg:    cfg,
	}
}

type SecureDocResult struct {
	DocToken string `json:"doc_token"`
	DocURL   string `json:"doc_url"`
	Summary  string `json:"summary"` // 非敏感说明文字（不含任何连接信息）
	// ContentHash 写入文档的正文 sha256（hex），用于判断凭据是否变化以复用旧文档
	ContentHash string `json:"content_hash"`
}

// secureDocSummary 私密文档的非敏感说明
const secureDocSummary = "开发机与 Git 连接信息已写入私密文档（仅本人可见，已关闭链接分享）"

// DevProfileHash 对将写入私密文档的正文做 sha256（hex）；dev 为 nil 返回空串。
// 与 CreateEncryptedDevEnvDoc 返回的 ContentHash 一致，可在不建文档时先比较凭据是否变化。
func DevProfileHash(dev *model.DeveloperProfile) string {
	if dev == nil {
		return ""
	}
	return contentHash(buildDocContent(dev))
}

func contentHash(content string) string {
	sum := sha256.Sum256([]byte(content))
	return hex.EncodeToString(sum[:])
}

// CreateEncryptedDevEnvDoc 以开发者本人身份创建私密云文档，写入个人开发机与 Git 连接信息。
// 文档是个人级的，与具体开发项无关（task 可为 nil，且不写入任何任务信息）。
// 创建后立即关闭链接分享（link_share_entity=closed、security_entity=only_full_access），失败即返回错误；
// 不再给任何机器人或他人添加协作者——呆呆鸟以消息发送者（开发者本人）的身份读取。
func (s *DriveSecureService) CreateEncryptedDevEnvDoc(task *model.Task, dev *model.DeveloperProfile) (*SecureDocResult, error) {
	snapshot := s.cfg.Snapshot()
	_ = task // 文档与具体开发项无关，保留参数仅为兼容签名
	if dev == nil {
		return nil, fmt.Errorf("创建私密环境云文档失败：开发者信息为空")
	}
	devName := strings.TrimSpace(dev.DeveloperName)
	if devName == "" {
		devName = "开发者"
	}
	docTitle := fmt.Sprintf("【私密】%s 的开发机与 Git 连接信息", devName)
	payloadContent := buildDocContent(dev)
	hash := contentHash(payloadContent)

	// 如果处于 Mock 模式或未配置 AppSecret，生成模拟私密文档
	if snapshot.Server.Mock || snapshot.Feishu.AppID == "" {
		mockToken := fmt.Sprintf("doxcn_sec_%d", time.Now().UnixNano())
		mockURL := fmt.Sprintf("https://feishu.cn/docx/%s", mockToken)
		log.Printf("🔒 [私密文档] 离线模拟生成: %s", mockURL)
		return &SecureDocResult{
			DocToken:    mockToken,
			DocURL:      mockURL,
			Summary:     secureDocSummary,
			ContentHash: hash,
		}, nil
	}

	// 1. 以本人身份创建飞书云文档 (Docx)，默认在本人云空间根目录
	createReq := map[string]interface{}{
		"folder_token": "",
		"title":        docTitle,
	}

	respBytes, err := s.client.DoUserRequest("POST", "/open-apis/docx/v1/documents", createReq)
	if err != nil {
		return nil, fmt.Errorf("创建私密环境云文档失败: %w", err)
	}

	var createResp struct {
		Code int    `json:"code"`
		Msg  string `json:"msg"`
		Data struct {
			Document struct {
				DocumentID string `json:"document_id"`
			} `json:"document"`
		} `json:"data"`
	}

	if err := json.Unmarshal(respBytes, &createResp); err != nil {
		return nil, fmt.Errorf("解析飞书创建云文档响应失败: %w", err)
	}
	if createResp.Code != 0 {
		return nil, fmt.Errorf("飞书创建云文档返回错误 [code=%d]: %s", createResp.Code, createResp.Msg)
	}

	docToken := createResp.Data.Document.DocumentID
	if docToken == "" {
		return nil, fmt.Errorf("飞书创建云文档未返回 document_id")
	}
	docURL := fmt.Sprintf("https://feishu.cn/docx/%s", docToken)

	// 2. 【安全】先关闭链接分享，再写入连接信息；失败则不写入
	if err := s.closePublicPermission(docToken); err != nil {
		return nil, fmt.Errorf("关闭私密文档 %s 的链接分享失败（文档已创建但未写入连接信息，请手动删除）: %w", docToken, err)
	}

	// 3. 写入开发机与 Git 连接信息 (Docx Block 格式)
	if err := s.appendDocContent(docToken, payloadContent); err != nil {
		return nil, fmt.Errorf("向私密文档 %s 写入连接信息失败: %w", docToken, err)
	}

	log.Printf("🔒 [私密文档] 已创建并关闭链接分享: %s", docURL)

	return &SecureDocResult{
		DocToken:    docToken,
		DocURL:      docURL,
		Summary:     secureDocSummary,
		ContentHash: hash,
	}, nil
}

// closePublicPermission 关闭文档链接分享，并限制仅可管理者可复制/打印/下载（PATCH /drive/v2/permissions/:token/public?type=docx）
func (s *DriveSecureService) closePublicPermission(token string) error {
	path := fmt.Sprintf("/open-apis/drive/v2/permissions/%s/public?type=docx", url.PathEscape(token))
	body := map[string]interface{}{
		"link_share_entity":          "closed",
		"security_entity":            "only_full_access",
		"copy_entity":                "only_full_access",
		"share_entity":               "same_tenant",
		"manage_collaborator_entity": "collaborator_full_access",
	}
	respBytes, err := s.client.DoUserRequest("PATCH", path, body)
	return checkBizCode(respBytes, err)
}

// DeleteDoc 以本人身份删除一份云文档（DELETE /open-apis/drive/v1/files/:token?type=docx）。
// 「重新生成」私密文档时用来作废旧文档（旧文档里还留着旧凭据）。需要用户授权里有云空间删除权限，
// 没有该权限时会返回错误，调用方按「尽力而为」处理。mock / 离线模式不访问飞书，直接成功。
func (s *DriveSecureService) DeleteDoc(token string) error {
	snapshot := s.cfg.Snapshot()
	token = strings.TrimSpace(token)
	if token == "" {
		return fmt.Errorf("文档 token 为空")
	}
	if snapshot.Server.Mock || snapshot.Feishu.AppID == "" {
		return nil
	}
	path := fmt.Sprintf("/open-apis/drive/v1/files/%s?type=docx", url.PathEscape(token))
	respBytes, err := s.client.DoUserRequest("DELETE", path, nil)
	return checkBizCode(respBytes, err)
}

// checkBizCode 检查请求错误与飞书业务 code
func checkBizCode(respBytes []byte, err error) error {
	if err != nil {
		return err
	}
	var r struct {
		Code int    `json:"code"`
		Msg  string `json:"msg"`
	}
	if jErr := json.Unmarshal(respBytes, &r); jErr != nil {
		return fmt.Errorf("解析飞书响应失败: %w", jErr)
	}
	if r.Code != 0 {
		return fmt.Errorf("飞书接口返回错误 [code=%d]: %s", r.Code, r.Msg)
	}
	return nil
}

// appendDocContent 向云文档中插入文本块（按换行拆成多个段落 text block）
func (s *DriveSecureService) appendDocContent(docToken, text string) error {
	path := fmt.Sprintf("/open-apis/docx/v1/documents/%s/blocks/%s/children", url.PathEscape(docToken), url.PathEscape(docToken))

	body := map[string]any{"children": devDocTextBlocks(text)}
	return s.devDocRequest("POST", path, body, nil)
}

// buildDocContent 私密文档正文：仅包含开发者本人的开发机与 Git 连接信息，不含任何任务信息（输出须确定，供 ContentHash 比较）
func buildDocContent(dev *model.DeveloperProfile) string {
	doc := fmt.Sprintf(`iBPC 开发工作台 - 个人开发机与 Git 连接信息
--------------------------------------------------
本文档仅本人可见（已关闭链接分享），请勿转发、勿在群内回显其中任何内容。
呆呆鸟仅在以本人身份发起的协同中读取本文档。

【开发者】：%s (%s)

【开发机】：
%s

【Git 代码仓】：
%s
【环境与运行参数】：
%s
--------------------------------------------------`,
		dev.DeveloperName, dev.EmployeeID,
		formatServer(dev.Server),
		formatRepos(dev),
		formatCustomEnv(dev.CustomEnv),
	)
	if dev.ConnectionNotes != nil && strings.TrimSpace(*dev.ConnectionNotes) != "" {
		doc += "\n\n【其他连接信息】\n" + *dev.ConnectionNotes
	}
	return doc
}

func formatServer(server model.ServerProfile) string {
	var b strings.Builder
	fmt.Fprintf(&b, "- 主机 IP / 域名: %s\n- SSH 端口: %d\n", server.Host, server.Port)
	if server.Credentials == nil {
		// Keep the old document hash stable for profiles still using the legacy fields.
		fmt.Fprintf(&b, "- SSH 账号: %s\n- SSH 密码: %s\n- SSH 私钥: %s\n- 远程工作根目录: %s",
			server.Username, server.Password, server.SSHKey, server.WorkDir)
		return b.String()
	}
	fmt.Fprintf(&b, "- 远程工作根目录: %s\n", server.WorkDir)
	if len(server.Credentials) == 0 {
		b.WriteString("（未配置登录凭据）")
	}

	for i, entry := range server.CredentialEntries() {
		name := strings.TrimSpace(entry.Name)
		if name == "" {
			name = fmt.Sprintf("登录方式 %d", i+1)
		}
		fmt.Fprintf(&b, "%s\n- SSH 账号: %s\n", name, entry.Username)
		switch entry.Type {
		case model.ServerAuthPassword:
			fmt.Fprintf(&b, "- SSH 密码: %s\n", entry.Password)
		case model.ServerAuthSSHKey:
			fmt.Fprintf(&b, "- SSH 私钥: %s\n", entry.SSHKey)
		}
	}
	return strings.TrimSuffix(b.String(), "\n")
}

// formatRepos 私密文档里的仓库清单：多个仓库逐个列出，标出默认仓库与名称（群话题里只会提到名称）
func formatRepos(dev *model.DeveloperProfile) string {
	d := *dev
	d.Repos = append([]model.GitProfile(nil), dev.Repos...)
	d.NormalizeRepos()
	if len(d.Repos) == 0 {
		return "（未配置）\n"
	}
	var b strings.Builder
	for i, r := range d.Repos {
		def := ""
		if r.Default {
			def = "（默认）"
		}
		fmt.Fprintf(&b, "%d. %s%s\n- 仓库地址: %s\n- Git 账号: %s\n- 访问凭据 (Token/密码): %s\n- 目标分支: %s\n",
			i+1, r.DisplayName(), def, r.RepoURL, r.Username, r.Token, r.Branch)
	}
	return b.String()
}

func formatCustomEnv(env map[string]string) string {
	if len(env) == 0 {
		return "无特殊环境变量"
	}
	b, _ := json.MarshalIndent(env, "", "  ")
	return string(b)
}
