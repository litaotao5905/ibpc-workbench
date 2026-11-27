package feishu

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
)

var ErrInvalidWorkspaceURL = errors.New("请输入有效的飞书链接，支持云盘文件夹、知识库、文档、表格、多维表格、文件、幻灯片和思维笔记")

// WorkspaceLinkNode builds the node identity from a supported Feishu URL.
func WorkspaceLinkNode(raw string) (WSNode, error) {
	link, ok := ParseFeishuLink(raw)
	if !ok {
		return WSNode{}, ErrInvalidWorkspaceURL
	}
	u, _ := url.Parse(strings.TrimSpace(raw))
	path := strings.Split(strings.Trim(u.Path, "/"), "/")
	segments := 2
	n := WSNode{Source: "drive", Kind: "file", Token: link.Token, ObjType: link.Kind}
	switch link.Kind {
	case "folder":
		segments = 3
		n.Kind, n.Expandable = "folder", true
	case "wiki":
		n.Source, n.Kind, n.ObjType = "wiki", "node", ""
	}
	n.URL = "https://" + strings.ToLower(u.Hostname()) + "/" + strings.Join(path[:segments], "/")
	return n, nil
}

func (s *IMService) ResolveWorkspaceNode(node WSNode, name string) (WSNode, error) {
	name = strings.TrimSpace(name)
	if node.Source == "wiki" {
		info, err := s.GetWikiNode(node.Token)
		if err != nil {
			return WSNode{}, err
		}
		node.SpaceID, node.Token, node.ObjType = info.SpaceID, info.NodeToken, info.ObjType
		node.Name, node.Expandable = info.Title, info.HasChild
	} else {
		title, resolvedURL, metaErr := s.workspaceDriveMetadata(node)
		if node.Kind == "folder" {
			if _, _, err := s.BrowseDrive(node.Token, ""); err != nil {
				if IsMissingScopeError(err) || errors.Is(err, ErrUserAuthRequired) || errors.Is(err, ErrUserAuthExpired) {
					return WSNode{}, err
				}
				return WSNode{}, fmt.Errorf("无法读取该文件夹目录，可能没有访问权限，或飞书开放接口暂不支持读取此外部共享文件夹：%w", err)
			}
		} else if metaErr != nil {
			return WSNode{}, metaErr
		}
		node.Name = title
		if resolved, err := WorkspaceLinkNode(resolvedURL); err == nil && resolved.Token == node.Token && resolved.ObjType == node.ObjType {
			node.URL = resolved.URL
		}
	}
	if strings.TrimSpace(node.Name) == "" {
		node.Name = name
	}
	if node.Name == "" {
		node.Name = map[string]string{"folder": "飞书文件夹", "node": "飞书知识库节点", "file": "飞书文件"}[node.Kind]
	}
	return node, nil
}

func (s *IMService) workspaceDriveMetadata(node WSNode) (string, string, error) {
	const action = "读取飞书文件信息"
	b, err := s.client.DoUserRequest(http.MethodPost, "/open-apis/drive/v1/metas/batch_query", map[string]any{
		"request_docs": []map[string]string{{"doc_type": node.ObjType, "doc_token": node.Token}},
		"with_url":     true,
	})
	if err != nil {
		return "", "", fmt.Errorf("%s失败：%w", action, err)
	}
	raw, err := parseEnvelope(b, action)
	if err != nil {
		return "", "", err
	}
	var data struct {
		Metas []struct {
			Token string `json:"doc_token"`
			Type  string `json:"doc_type"`
			Title string `json:"title"`
			URL   string `json:"url"`
		} `json:"metas"`
		Failed []struct {
			Token string `json:"token"`
			Code  int    `json:"code"`
		} `json:"failed_list"`
	}
	if err := json.Unmarshal(raw, &data); err != nil {
		return "", "", fmt.Errorf("%s失败：响应格式错误", action)
	}
	for _, m := range data.Metas {
		if m.Token == node.Token && m.Type == node.ObjType {
			return m.Title, m.URL, nil
		}
	}
	for _, failure := range data.Failed {
		if failure.Token == node.Token && failure.Code == 99991679 {
			return "", "", permissionHint(failure.Code, "")
		}
	}
	return "", "", errors.New("找不到该飞书文件，或当前用户无权读取")
}
