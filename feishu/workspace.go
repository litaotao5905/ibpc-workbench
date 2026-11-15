package feishu

import (
	"encoding/json"
	"fmt"
	"net/url"
 "strings"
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
