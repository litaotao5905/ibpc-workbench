package feishu

import (
	"encoding/json"
	"fmt"
	"net/url"
	"strings"
	"time"
)

// WSNode 目录树里的一个节点（云盘或知识库）
type WSNode struct {
	Name       string `json:"name"`
	Source     string `json:"source"` // drive | wiki
	Kind       string `json:"kind"`   // folder | file | space | node
	Token      string `json:"token"`
	SpaceID    string `json:"space_id,omitempty"`
	ObjType    string `json:"obj_type,omitempty"`
	URL        string `json:"url,omitempty"`
	Expandable bool   `json:"expandable"`
}

func (s *IMService) userGet(path string, q url.Values, what string) (json.RawMessage, error) {
	if len(q) > 0 {
		path += "?" + q.Encode()
	}
	b, err := s.client.DoUserRequest("GET", path, nil)
	if err != nil {
		return nil, fmt.Errorf("%s失败: %w", what, err)
	}
	return parseEnvelope(b, what)
}

// BrowseDrive 列云盘文件夹下一层（folderToken 为空=我的空间根目录）
func (s *IMService) BrowseDrive(folderToken, pageToken string) ([]WSNode, string, error) {
	q := url.Values{}
	q.Set("page_size", "200")
	if folderToken != "" {
		q.Set("folder_token", folderToken)
	}
	if pageToken != "" {
		q.Set("page_token", pageToken)
	}
	raw, err := s.userGet("/open-apis/drive/v1/files", q, "读取云盘目录")
	if err != nil {
		return nil, "", err
	}
	var d struct {
		Files []struct {
			Name         string `json:"name"`
			Token        string `json:"token"`
			Type         string `json:"type"`
			URL          string `json:"url"`
			ShortcutInfo *struct {
				TargetToken string `json:"target_token"`
				TargetType  string `json:"target_type"`
			} `json:"shortcut_info"`
		} `json:"files"`
		HasMore       bool   `json:"has_more"`
		NextPageToken string `json:"next_page_token"`
	}
	if err := json.Unmarshal(raw, &d); err != nil {
		return nil, "", fmt.Errorf("读取云盘目录：解析响应失败: %w", err)
	}
	out := make([]WSNode, 0, len(d.Files))
	for _, f := range d.Files {
		n := WSNode{Name: f.Name, Source: "drive", Token: f.Token, URL: f.URL, ObjType: f.Type}
		if f.Type == "shortcut" && f.ShortcutInfo != nil {
			n.Token, n.ObjType = f.ShortcutInfo.TargetToken, f.ShortcutInfo.TargetType
		}
		if n.ObjType == "folder" {
			n.Kind, n.Expandable = "folder", true
		} else {
			n.Kind = "file"
		}
		out = append(out, n)
	}
	next := ""
	if d.HasMore {
		next = d.NextPageToken
	}
	return out, next, nil
}

// BrowseWikiSpaces 列我能看到的知识库空间
func (s *IMService) BrowseWikiSpaces(pageToken string) ([]WSNode, string, error) {
	q := url.Values{}
	q.Set("page_size", "50")
	if pageToken != "" {
		q.Set("page_token", pageToken)
	}
	raw, err := s.userGet("/open-apis/wiki/v2/spaces", q, "读取知识库列表")
	if err != nil {
		return nil, "", err
	}
	var d struct {
		Items []struct {
			Name    string `json:"name"`
			SpaceID string `json:"space_id"`
		} `json:"items"`
		HasMore   bool   `json:"has_more"`
		PageToken string `json:"page_token"`
	}
	if err := json.Unmarshal(raw, &d); err != nil {
		return nil, "", fmt.Errorf("读取知识库列表：解析响应失败: %w", err)
	}
	out := make([]WSNode, 0, len(d.Items))
	for _, it := range d.Items {
		out = append(out, WSNode{Name: it.Name, Source: "wiki", Kind: "space", SpaceID: it.SpaceID, Expandable: true})
	}
	next := ""
	if d.HasMore {
		next = d.PageToken
	}
	return out, next, nil
}

// BrowseWikiNodes 列知识库某节点的下一层（parent 为空=空间根）。节点链接通过元数据批量补全。
func (s *IMService) BrowseWikiNodes(spaceID, parent, pageToken string) ([]WSNode, string, error) {
	q := url.Values{}
	q.Set("page_size", "50")
	if parent != "" {
		q.Set("parent_node_token", parent)
	}
	if pageToken != "" {
		q.Set("page_token", pageToken)
	}
	raw, err := s.userGet("/open-apis/wiki/v2/spaces/"+url.PathEscape(spaceID)+"/nodes", q, "读取知识库节点")
	if err != nil {
		return nil, "", err
	}
	var d struct {
		Items []struct {
			NodeToken string `json:"node_token"`
			ObjToken  string `json:"obj_token"`
			ObjType   string `json:"obj_type"`
			Title     string `json:"title"`
			HasChild  bool   `json:"has_child"`
		} `json:"items"`
		HasMore   bool   `json:"has_more"`
		PageToken string `json:"page_token"`
	}
	if err := json.Unmarshal(raw, &d); err != nil {
		return nil, "", fmt.Errorf("读取知识库节点：解析响应失败: %w", err)
	}
	out := make([]WSNode, 0, len(d.Items))
	var docs []map[string]string
	idx := map[string]int{}
	for i, it := range d.Items {
		out = append(out, WSNode{Name: it.Title, Source: "wiki", Kind: "node", Token: it.NodeToken, SpaceID: spaceID, ObjType: it.ObjType, Expandable: it.HasChild})
		if it.ObjToken != "" && it.ObjType != "" {
			docs = append(docs, map[string]string{"doc_token": it.ObjToken, "doc_type": it.ObjType})
			idx[it.ObjType+"|"+it.ObjToken] = i
		}
	}
	if len(docs) > 0 {
		if b, e := s.client.DoUserRequest("POST", "/open-apis/drive/v1/metas/batch_query", map[string]interface{}{"request_docs": docs, "with_url": true}); e == nil {
			var r struct {
				Code int `json:"code"`
				Data struct {
					Metas []struct {
						DocToken string `json:"doc_token"`
						DocType  string `json:"doc_type"`
						URL      string `json:"url"`
					} `json:"metas"`
				} `json:"data"`
			}
			if json.Unmarshal(b, &r) == nil && r.Code == 0 {
				for _, m := range r.Data.Metas {
					if i, ok := idx[m.DocType+"|"+m.DocToken]; ok {
						out[i].URL = m.URL
					}
				}
			}
		}
	}
	for i := range out {
		if out[i].URL == "" && out[i].Token != "" {
			out[i].URL = "https://www.feishu.cn/wiki/" + out[i].Token
		}
	}
	next := ""
	if d.HasMore {
		next = d.PageToken
	}
	return out, next, nil
}

// WikiNodeInfo reads the real space/parent/object identity using the current
// user's Feishu token. Never rely on a client-supplied space ID for a wiki link.
type WikiNodeInfo struct {
 SpaceID string `json:"space_id"`
 NodeToken string `json:"node_token"`
 ObjToken string `json:"obj_token"`
 ObjType string `json:"obj_type"`
 Title string `json:"title"`
 HasChild bool `json:"has_child"`
}
func (s *IMService) GetWikiNode(nodeToken string)(WikiNodeInfo,error) {
 if !ValidLinkToken(nodeToken){return WikiNodeInfo{},fmt.Errorf("知识库节点标识无效")}
 raw,err:=s.userGet("/open-apis/wiki/v2/spaces/get_node",
  url.Values{"token":{nodeToken},"obj_type":{"wiki"}},"验证知识库节点权限")
 if err!=nil{return WikiNodeInfo{},err}
 var data struct{Node WikiNodeInfo `json:"node"`}
 if err:=json.Unmarshal(raw,&data);err!=nil{return WikiNodeInfo{},fmt.Errorf("知识库节点信息格式错误")}
 if data.Node.SpaceID==""||data.Node.NodeToken!=nodeToken{return WikiNodeInfo{},fmt.Errorf("无法核实知识库节点所属空间")}
 return data.Node,nil
}

// CopyWikiNode makes a COPY of a Wiki page under a target Wiki parent.
// This never moves the source; Feishu enforces the current user's read/write
// permissions on both source and destination.
func (s *IMService) CopyWikiNode(sourceNode,targetSpace,targetParent,title string)(string,string,error) {
 if !ValidLinkToken(sourceNode)||strings.TrimSpace(targetSpace)==""||
   (targetParent!=""&&!ValidLinkToken(targetParent)){
   return "","",fmt.Errorf("知识库复制参数不正确")
 }
 origin,err:=s.GetWikiNode(sourceNode)
 if err!=nil{return "","",err}
 if targetParent!=""{
   dst,err:=s.GetWikiNode(targetParent)
   if err!=nil{return "","",fmt.Errorf("无权访问目标知识库目录: %w",err)}
   if dst.SpaceID!=targetSpace{return "","",fmt.Errorf("目标节点不属于指定知识库")}
 }
 body:=map[string]string{"target_space_id":targetSpace}
 if targetParent!=""{body["target_parent_token"]=targetParent}
 if strings.TrimSpace(title)!="" {body["title"]=strings.TrimSpace(title)}
 b,err:=s.client.DoUserRequest("POST","/open-apis/wiki/v2/spaces/"+
   url.PathEscape(origin.SpaceID)+"/nodes/"+url.PathEscape(origin.NodeToken)+"/copy",body)
 if err!=nil{return "","",fmt.Errorf("复制知识库页面失败: %w",err)}
 raw,err:=parseEnvelope(b,"复制知识库页面")
 if err!=nil{return "","",err}
 var resp struct{ Node struct{NodeToken string `json:"node_token"`;Title string `json:"title"`} `json:"node"` }
 if err:=json.Unmarshal(raw,&resp);err!=nil||resp.Node.NodeToken=="" {
  return "","",fmt.Errorf("复制知识库页面失败：返回值缺少节点标识")
 }
 resultTitle:=resp.Node.Title
 if resultTitle==""{resultTitle=title}
 if resultTitle==""{resultTitle=origin.Title}
 return resultTitle,"https://www.feishu.cn/wiki/"+resp.Node.NodeToken,nil
}

// CopyDriveFile 把云文档 / 文件复制一份到云盘文件夹，返回新文件 token 与链接
func (s *IMService) CopyDriveFile(token, docType, folderToken, name string) (string, string, error) {
	b, err := s.client.DoUserRequest("POST", "/open-apis/drive/v1/files/"+url.PathEscape(token)+"/copy", map[string]string{"name": name, "type": docType, "folder_token": folderToken})
	if err != nil {
		return "", "", fmt.Errorf("复制文件失败: %w", err)
	}
	raw, err := parseEnvelope(b, "复制文件")
	if err != nil {
		return "", "", err
	}
	var d struct {
		File struct {
			Token string `json:"token"`
			URL   string `json:"url"`
		} `json:"file"`
	}
	if json.Unmarshal(raw, &d) != nil || d.File.Token == "" {
		return "", "", fmt.Errorf("复制文件失败：响应缺少新文件 token")
	}
	return d.File.Token, d.File.URL, nil
}

const workspaceStageFolderName = "iBPC工作台暂存"

var wikiMovePollInterval = 600 * time.Millisecond

// GetDriveRootFolderToken 获取当前授权用户的个人云空间根目录 folder_token。
func (s *IMService) GetDriveRootFolderToken() (string, error) {
	raw, err := s.userGet("/open-apis/drive/explorer/v2/root_folder/meta", nil, "获取个人云盘根目录")
	if err != nil {
		return "", err
	}
	var d struct {
		Token string `json:"token"`
	}
	if err := json.Unmarshal(raw, &d); err != nil || strings.TrimSpace(d.Token) == "" {
		return "", fmt.Errorf("获取个人云盘根目录失败：响应缺少 token")
	}
	return strings.TrimSpace(d.Token), nil
}

// EnsureWorkspaceStageFolder 返回用户个人云盘中的「iBPC工作台暂存」目录 token（不存在时新建，新建受限时回退个人根目录）。
func (s *IMService) EnsureWorkspaceStageFolder() (string, error) {
	rootToken, err := s.GetDriveRootFolderToken()
	if err != nil {
		return "", err
	}
	if nodes, _, listErr := s.BrowseDrive(rootToken, ""); listErr == nil {
		for _, n := range nodes {
			if n.Kind == "folder" && n.Name == workspaceStageFolderName && ValidLinkToken(n.Token) {
				return n.Token, nil
			}
		}
	}
	b, postErr := s.client.DoUserRequest("POST", "/open-apis/drive/v1/files/create_folder", map[string]string{
		"name":         workspaceStageFolderName,
		"folder_token": rootToken,
	})
	if postErr != nil {
		return rootToken, nil
	}
	raw, envErr := parseEnvelope(b, "创建暂存文件夹")
	if envErr != nil {
		return rootToken, nil
	}
	var created struct {
		Token string `json:"token"`
	}
	if json.Unmarshal(raw, &created) == nil && ValidLinkToken(created.Token) {
		return created.Token, nil
	}
	return rootToken, nil
}

// DeleteDriveFile 移入回收站清理暂存云盘文件（最佳努力）。
func (s *IMService) DeleteDriveFile(token, docType string) error {
	if !ValidLinkToken(token) || strings.TrimSpace(docType) == "" {
		return fmt.Errorf("文件删除参数无效")
	}
	path := "/open-apis/drive/v1/files/" + url.PathEscape(token) + "?type=" + url.QueryEscape(docType)
	b, err := s.client.DoUserRequest("DELETE", path, nil)
	if err != nil {
		return fmt.Errorf("清理暂存文件失败: %w", err)
	}
	_, err = parseEnvelope(b, "清理暂存文件")
	return err
}

func isWikiMoveSupportedObjType(t string) bool {
	switch t {
	case "docx", "sheet", "bitable", "mindnote", "slides", "file":
		return true
	}
	return false
}

// MoveDocToWiki 将云空间文件或云文档移动至目标知识库空间/节点下，返回新节点的 node_token、标题和链接。
func (s *IMService) MoveDocToWiki(spaceID, parentNodeToken, objType, objToken string) (nodeToken, title, link string, err error) {
	spaceID = strings.TrimSpace(spaceID)
	parentNodeToken = strings.TrimSpace(parentNodeToken)
	objType = strings.TrimSpace(objType)
	objToken = strings.TrimSpace(objToken)
	if spaceID == "" || !ValidLinkToken(objToken) || (parentNodeToken != "" && !ValidLinkToken(parentNodeToken)) {
		return "", "", "", fmt.Errorf("移入知识库参数无效")
	}
	if !isWikiMoveSupportedObjType(objType) {
		return "", "", "", fmt.Errorf("暂不支持将「%s」类型直接移入知识库", objType)
	}
	if parentNodeToken != "" {
		dst, err := s.GetWikiNode(parentNodeToken)
		if err != nil {
			return "", "", "", fmt.Errorf("无权访问目标知识库目录: %w", err)
		}
		if dst.SpaceID != spaceID {
			return "", "", "", fmt.Errorf("目标节点不属于指定知识库")
		}
	}

	body := map[string]string{
		"obj_type":  objType,
		"obj_token": objToken,
	}
	if parentNodeToken != "" {
		body["parent_wiki_token"] = parentNodeToken
	}
	b, err := s.client.DoUserRequest("POST", "/open-apis/wiki/v2/spaces/"+url.PathEscape(spaceID)+"/nodes/move_docs_to_wiki", body)
	if err != nil {
		if IsPermissionError(err) || IsMissingScopeError(err) {
			return "", "", "", fmt.Errorf("%w: 移入知识库失败: %w", ErrDrivePermission, err)
		}
		return "", "", "", fmt.Errorf("移入知识库失败: %w", err)
	}
	raw, err := parseEnvelope(b, "移入知识库")
	if err != nil {
		return "", "", "", err
	}
	var resp struct {
		WikiToken string `json:"wiki_token"`
		TaskID    string `json:"task_id"`
		Applied   bool   `json:"applied"`
	}
	if err := json.Unmarshal(raw, &resp); err != nil {
		return "", "", "", fmt.Errorf("移入知识库响应解析失败: %w", err)
	}
	wikiToken := strings.TrimSpace(resp.WikiToken)
	if wikiToken == "" && strings.TrimSpace(resp.TaskID) != "" {
		var pollTitle string
		wikiToken, pollTitle, err = s.waitWikiMoveTask(strings.TrimSpace(resp.TaskID))
		if err != nil {
			return "", "", "", err
		}
		title = pollTitle
	}
	if wikiToken == "" {
		return "", "", "", fmt.Errorf("移入知识库未返回目标节点标识")
	}
	if title == "" {
		if info, infoErr := s.GetWikiNode(wikiToken); infoErr == nil && info.Title != "" {
			title = info.Title
		}
	}
	return wikiToken, title, "https://www.feishu.cn/wiki/" + wikiToken, nil
}

func (s *IMService) waitWikiMoveTask(taskID string) (wikiToken, title string, err error) {
	path := "/open-apis/wiki/v2/tasks/" + url.PathEscape(taskID) + "?task_type=move"
	for attempt := 0; attempt < 25; attempt++ {
		if attempt > 0 && wikiMovePollInterval > 0 {
			time.Sleep(wikiMovePollInterval)
		}
		raw, err := s.userGet(path, nil, "查询知识库移动任务")
		if err != nil {
			return "", "", err
		}
		var resp struct {
			Task struct {
				TaskID     string `json:"task_id"`
				MoveResult []struct {
					Node struct {
						NodeToken string `json:"node_token"`
						Title     string `json:"title"`
					} `json:"node"`
					WikiToken string `json:"wiki_token"`
					Status    int    `json:"status"`
					StatusMsg string `json:"status_msg"`
				} `json:"move_result"`
			} `json:"task"`
		}
		if err := json.Unmarshal(raw, &resp); err != nil {
			return "", "", fmt.Errorf("解析知识库移动任务失败: %w", err)
		}
		if len(resp.Task.MoveResult) == 0 {
			continue
		}
		res := resp.Task.MoveResult[0]
		tok := strings.TrimSpace(res.Node.NodeToken)
		if tok == "" {
			tok = strings.TrimSpace(res.WikiToken)
		}
		msg := strings.TrimSpace(res.StatusMsg)
		if res.Status == 0 && tok != "" {
			return tok, strings.TrimSpace(res.Node.Title), nil
		}
		// 飞书异步移动任务 status == 1 / status_msg == "processing" 表示仍在处理中，需继续轮询；
		// status < 0（如 -1）或其余非 0/1 状态才是失败。
		if res.Status == 1 || strings.EqualFold(msg, "processing") {
			continue
		}
		if msg == "" {
			msg = fmt.Sprintf("错误码 %d", res.Status)
		}
		if strings.Contains(strings.ToLower(msg), "permission") {
			return "", "", fmt.Errorf("%w: 移入知识库失败: %s", ErrDrivePermission, msg)
		}
		return "", "", fmt.Errorf("移入知识库失败: %s", msg)
	}
	return "", "", fmt.Errorf("移入知识库处理超时，请稍后在飞书知识库中查看结果")
}
