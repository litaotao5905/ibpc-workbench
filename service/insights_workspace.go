package service

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"ibpc-workbench/feishu"
	"ibpc-workbench/model"
)

const (
	insightWorkspaceMaxEntries = 80
	insightWorkspaceTopFolders = 6
	insightWorkspaceMaxDepth   = 4
	insightWorkspaceProofPages = 24
	insightWorkspaceTextLimit  = 12000
)

var (
	errInsightWorkspaceUnbound = errors.New("无法确认该资料属于当前项目工作区")
	errInsightWorkspaceRead    = errors.New("无法访问该工作区资料，请确认当前账号有飞书源文件访问权限")
)

type InsightWorkspaceLinkSummary struct {
	Source  string `json:"source"`
	Kind    string `json:"kind"`
	Token   string `json:"-"`
	SpaceID string `json:"-"`
	ObjType string `json:"obj_type"`
	Name    string `json:"name"`
	Scope   string `json:"scope"`
}

type InsightWorkspaceNode struct {
	feishu.WSNode
	Scope       string `json:"scope"`
	ParentToken string `json:"parent_token,omitempty"`
}

type InsightWorkspaceFileContent struct {
	Title     string `json:"title"`
	Source    string `json:"source"`
	Token     string `json:"token"`
	URL       string `json:"url,omitempty"`
	Text      string `json:"text"`
	Truncated bool   `json:"truncated"`
}

func (s *WorkbenchService) InsightWorkspaceLinksForViewer(openID string) []model.WorkspaceLink {
	project := s.GetProject(s.projectID)
	if openID == "" || project == nil {
		return nil
	}
	type linkKey struct{ source, kind, space, token string }
	indices := make(map[linkKey]int)
	links := make([]model.WorkspaceLink, 0, len(project.GlobalLinks))
	add := func(link model.WorkspaceLink, global bool) {
		key := linkKey{link.Source, link.Kind, link.SpaceID, link.Token}
		if i, ok := indices[key]; ok {
			canonical := &links[i]
			if canonical.Name == "" {
				canonical.Name = link.Name
			}
			if canonical.URL == "" {
				canonical.URL = link.URL
			}
			if canonical.ObjType == "" {
				canonical.ObjType = link.ObjType
			}
			return
		}
		link.IsGlobal = global
		indices[key] = len(links)
		links = append(links, link)
	}
	for _, link := range project.GlobalLinks {
		add(link, true)
	}
	for _, link := range s.store.GetWorkspaceLinks(openID, "project") {
		add(link, false)
	}
	return links
}

func (s *WorkbenchService) insightWorkspaceAuthError(openID string) error {
	if s.cfg.Snapshot().Server.Mock {
		return nil
	}
	auth := s.accountStore.GetUserAuthByOpenID(openID)
	if auth == nil || auth.OpenID != openID {
		return feishu.ErrUserAuthRequired
	}
	info := s.client.AuthInfoFor(auth)
	if !info.HasAuth {
		return feishu.ErrUserAuthRequired
	}
	if info.NeedReauth {
		return feishu.ErrUserAuthExpired
	}
	return nil
}

type insightWorkspaceAccess struct {
	svc     *WorkbenchService
	ctx     context.Context
	actor   Actor
	links   []model.WorkspaceLink
	client  *feishu.Client
	get     memoryUserGet
	authErr error
}

func (s *WorkbenchService) insightWorkspaceAccess(ctx context.Context, openID string) (*insightWorkspaceAccess, error) {
	links := s.InsightWorkspaceLinksForViewer(openID)
	a := &insightWorkspaceAccess{svc: s, ctx: ctx, actor: Actor{OpenID: openID}, links: links}
	if len(links) == 0 || s.cfg.Snapshot().Server.Mock {
		return a, nil
	}
	if err := s.insightWorkspaceAuthError(openID); err != nil {
		return nil, err
	}
	client, _ := s.memoryPersonalClient(ctx, a.actor)
	if client == nil {
		return nil, feishu.ErrUserAuthRequired
	}
	a.client = client
	get := memoryPersonalGET(ctx, client)
	a.get = func(path string) ([]byte, error) {
		if a.authErr != nil {
			return nil, a.authErr
		}
		body, err := get(path)
		switch {
		case errors.Is(err, feishu.ErrUserAuthRequired):
			a.authErr = feishu.ErrUserAuthRequired
		case errors.Is(err, feishu.ErrUserAuthExpired):
			a.authErr = feishu.ErrUserAuthExpired
		}
		return body, err
	}
	return a, nil
}

func (a *insightWorkspaceAccess) check() error {
	if a.authErr != nil {
		return a.authErr
	}
	if a.client != nil && !a.svc.memoryPersonalClientCurrent(a.actor, a.client.GetUserAuth()) {
		return feishu.ErrUserAuthExpired
	}
	if !slices.Equal(a.links, a.svc.InsightWorkspaceLinksForViewer(a.actor.OpenID)) {
		return errInsightWorkspaceUnbound
	}
	return nil
}

func insightWorkspaceScope(link model.WorkspaceLink) string {
	if link.IsGlobal {
		return "global"
	}
	return "personal_project"
}

func insightWorkspaceEntry(link model.WorkspaceLink) InsightWorkspaceNode {
	n := InsightWorkspaceNode{WSNode: feishu.WSNode{
		Source: link.Source, Kind: link.Kind, Token: link.Token, SpaceID: link.SpaceID,
		ObjType: link.ObjType, Name: link.Name, URL: link.URL,
		Expandable: link.Kind == "folder" || link.Kind == "space" || link.Kind == "node",
	}, Scope: insightWorkspaceScope(link)}
	if n.Source == "drive" && n.Kind == "file" && n.ObjType == "" {
		if parsed, ok := feishu.ParseFeishuLink(n.URL); ok && parsed.Token == n.Token {
			n.ObjType = parsed.Kind
		}
	}
	return n
}

func (a *insightWorkspaceAccess) safeText(raw string, limit int) string {
	var auth *model.FeishuUserAuth
	if a.client != nil {
		auth = a.client.GetUserAuth()
	}
	return insightWorkspaceSafeText(raw, limit, auth)
}

func insightWorkspaceSafeText(raw string, limit int, auth *model.FeishuUserAuth) string {
	if auth != nil {
		for _, credential := range []string{auth.AccessToken, auth.RefreshToken} {
			if credential != "" {
				raw = strings.ReplaceAll(raw, credential, "[敏感令牌已隐藏]")
			}
		}
	}
	return insightSafeText(raw, limit)
}

func insightWorkspaceURL(raw, source, token string) string {
	link, ok := feishu.ParseFeishuLink(raw)
	if ok && link.Token == token && ((link.Kind == "wiki") == (source == "wiki")) {
		u, err := url.Parse(strings.TrimSpace(raw))
		if err == nil && u.Scheme == "https" && u.User == nil && u.Port() == "" {
			// Keep the provider's domain and canonical object path only.
			segments := strings.Split(strings.Trim(u.Path, "/"), "/")
			size := 2
			if link.Kind == "folder" {
				size = 3
			}
			return "https://" + u.Host + "/" + strings.Join(segments[:size], "/")
		}
	}
	if source == "wiki" && feishu.ValidLinkToken(token) {
		return "https://www.feishu.cn/wiki/" + token
	}
	return ""
}

func (a *insightWorkspaceAccess) sanitizeNode(n InsightWorkspaceNode) InsightWorkspaceNode {
	n.Name = a.safeText(n.Name, 120)
	n.ObjType = a.safeText(n.ObjType, 32)
	n.URL = a.safeText(insightWorkspaceURL(n.URL, n.Source, n.Token), 300)
	if n.Token != "" && (!feishu.ValidLinkToken(n.Token) || a.safeText(n.Token, 64) != n.Token) {
		n.Token, n.URL, n.Expandable = "", "", false
	}
	if n.SpaceID != "" && (!safeMemoryID(n.SpaceID) || a.safeText(n.SpaceID, 160) != n.SpaceID) {
		n.SpaceID, n.Expandable = "", false
	}
	if n.ParentToken != "" && a.safeText(n.ParentToken, 64) != n.ParentToken {
		n.ParentToken = ""
	}
	return n
}

func (a *insightWorkspaceAccess) page(source, space, parent, cursor, scope string) ([]InsightWorkspaceNode, string, error) {
	if a.get == nil {
		var out []InsightWorkspaceNode
		for _, n := range mockBrowse(source, space, parent) {
			out = append(out, InsightWorkspaceNode{WSNode: n, Scope: scope, ParentToken: parent})
		}
		return out, "", nil
	}
	q := url.Values{"page_size": {"50"}}
	if cursor != "" {
		q.Set("page_token", cursor)
	}
	var out []InsightWorkspaceNode
	if source == "drive" {
		q.Set("folder_token", parent)
		var data struct {
			Files []struct {
				Name, Token, Type, URL string
			}
			HasMore bool   `json:"has_more"`
			Next    string `json:"next_page_token"`
		}
		if err := memoryReadFeishu(a.get, "/open-apis/drive/v1/files?"+q.Encode(), &data); err != nil {
			return nil, "", errInsightWorkspaceRead
		}
		for _, f := range data.Files {
			// A shortcut's target is outside the proof supplied by its folder.
			if !feishu.ValidLinkToken(f.Token) || f.Type == "shortcut" {
				continue
			}
			n := feishu.WSNode{Name: f.Name, Source: source, Kind: "file", Token: f.Token, ObjType: f.Type, URL: f.URL}
			if f.Type == "folder" {
				n.Kind, n.Expandable = "folder", true
			}
			out = append(out, InsightWorkspaceNode{WSNode: n, Scope: scope, ParentToken: parent})
		}
		if data.HasMore {
			return out, data.Next, nil
		}
		return out, "", nil
	}
	if parent != "" {
		q.Set("parent_node_token", parent)
	}
	var data struct {
		Items   []memoryWikiNode `json:"items"`
		HasMore bool             `json:"has_more"`
		Next    string           `json:"page_token"`
	}
	path := "/open-apis/wiki/v2/spaces/" + url.PathEscape(space) + "/nodes?" + q.Encode()
	if err := memoryReadFeishu(a.get, path, &data); err != nil {
		return nil, "", errInsightWorkspaceRead
	}
	for _, it := range data.Items {
		if !feishu.ValidLinkToken(it.Token) || it.SpaceID != space || (parent != "" && it.Parent != parent) {
			continue
		}
		n := feishu.WSNode{Name: it.Title, Source: source, Kind: "node", Token: it.Token, SpaceID: space, ObjType: it.ObjType, Expandable: it.HasChild}
		out = append(out, InsightWorkspaceNode{WSNode: n, Scope: scope, ParentToken: parent})
	}
	if data.HasMore {
		return out, data.Next, nil
	}
	return out, "", nil
}

func insightWorkspaceRoot(link model.WorkspaceLink) bool {
	switch {
	case link.Source == "drive":
		return link.Kind == "folder" && feishu.ValidLinkToken(link.Token)
	case link.Source == "wiki" && link.Kind == "space":
		return safeMemoryID(link.SpaceID)
	case link.Source == "wiki" && link.Kind == "node":
		return feishu.ValidLinkToken(link.Token) && (link.SpaceID == "" || safeMemoryID(link.SpaceID))
	}
	return false
}

func (a *insightWorkspaceAccess) directoryPages(n InsightWorkspaceNode, maxPages int, limit int) ([]InsightWorkspaceNode, error) {
	out := make([]InsightWorkspaceNode, 0)
	seen := map[string]bool{}
	for cursor := ""; maxPages > 0 && len(out) < limit && !seen[cursor]; maxPages-- {
		seen[cursor] = true
		nodes, next, err := a.page(n.Source, n.SpaceID, n.Token, cursor, n.Scope)
		if err != nil {
			return nil, err
		}
		out = append(out, nodes[:min(len(nodes), limit-len(out))]...)
		if next == "" || len(next) > 512 {
			break
		}
		cursor = next
	}
	return out, nil
}

// traverse proves a Drive target (or a mock Wiki target) from configured
// roots. Only directory entries returned for an already bound parent may
// extend the search.
func (a *insightWorkspaceAccess) traverse(source, space, token string) (InsightWorkspaceNode, error) {
	type branch struct {
		InsightWorkspaceNode
		depth int
	}
	var queue []branch
	for _, link := range a.links {
		if link.Source != source || (source == "wiki" && space != "" && space != link.SpaceID) {
			continue
		}
		n := insightWorkspaceEntry(link)
		if source == "drive" {
			n.SpaceID = ""
		}
		if token != "" && n.Token == token && (insightWorkspaceRoot(link) || source == "drive" && link.Kind == "file") {
			return n, nil
		}
		if insightWorkspaceRoot(link) {
			if source == "wiki" && link.Kind == "space" {
				n.Token = ""
				if token == "" {
					return n, nil
				}
			}
			if source == "drive" || n.SpaceID != "" {
				queue = append(queue, branch{InsightWorkspaceNode: n})
			}
		}
	}
	if token == "" {
		return InsightWorkspaceNode{}, errInsightWorkspaceUnbound
	}
	pages := insightWorkspaceProofPages
	visited := map[[2]string]bool{}
	for len(queue) > 0 && pages > 0 && a.ctx.Err() == nil && a.authErr == nil {
		n := queue[0]
		queue = queue[1:]
		key := [2]string{n.SpaceID, n.Token}
		if visited[key] || n.depth >= insightWorkspaceMaxDepth {
			continue
		}
		visited[key] = true
		seen := map[string]bool{}
		for cursor := ""; pages > 0 && !seen[cursor]; {
			seen[cursor] = true
			pages--
			nodes, next, err := a.page(source, n.SpaceID, n.Token, cursor, n.Scope)
			if err != nil {
				break
			}
			for _, child := range nodes {
				if child.Token == token {
					return child, nil
				}
				if child.Expandable {
					queue = append(queue, branch{InsightWorkspaceNode: child, depth: n.depth + 1})
				}
			}
			if next == "" || len(next) > 512 {
				break
			}
			cursor = next
		}
	}
	return InsightWorkspaceNode{}, errInsightWorkspaceUnbound
}

func (a *insightWorkspaceAccess) wikiNode(space, token string) (InsightWorkspaceNode, memoryWikiNode, error) {
	var roots []memoryWikiRoot
	scopes := make(map[memoryWikiRoot]string)
	for _, link := range a.links {
		if link.Source != "wiki" || !insightWorkspaceRoot(link) || (space != "" && link.SpaceID != "" && link.SpaceID != space) {
			continue
		}
		root := memoryWikiRoot{space: link.SpaceID}
		if link.Kind == "node" {
			root.node = link.Token
		}
		roots = append(roots, root)
		scopes[root] = insightWorkspaceScope(link)
	}
	if len(roots) == 0 {
		return InsightWorkspaceNode{}, memoryWikiNode{}, errInsightWorkspaceUnbound
	}
	node, err := memoryWikiNodeAt(a.get, token)
	if err != nil || (space != "" && space != node.SpaceID) {
		return InsightWorkspaceNode{}, memoryWikiNode{}, errInsightWorkspaceUnbound
	}
	root, err := memoryWikiBinding(a.get, roots, node)
	if err != nil {
		return InsightWorkspaceNode{}, memoryWikiNode{}, errInsightWorkspaceUnbound
	}
	n := feishu.WSNode{Name: node.Title, Source: "wiki", Kind: "node", Token: node.Token, SpaceID: node.SpaceID, ObjType: node.ObjType, Expandable: node.HasChild}
	if n.Name == "" {
		for _, link := range a.links {
			if link.Source == "wiki" && link.Kind == "node" && link.Token == token && (link.SpaceID == "" || link.SpaceID == node.SpaceID) {
				n.Name = link.Name
				break
			}
		}
	}
	return InsightWorkspaceNode{WSNode: n, Scope: scopes[root]}, node, nil
}

func validInsightWorkspaceTarget(source, space, token string) bool {
	switch source {
	case "drive":
		return space == "" && feishu.ValidLinkToken(token)
	case "wiki":
		return (space == "" || safeMemoryID(space)) && (feishu.ValidLinkToken(token) || token == "" && space != "")
	}
	return false
}

func (s *WorkbenchService) ListInsightWorkspaceFiles(ctx context.Context, openID, source, space, parent string) ([]InsightWorkspaceNode, error) {
	top := source == "" && space == "" && parent == ""
	if !top && !validInsightWorkspaceTarget(source, space, parent) {
		return nil, errInsightWorkspaceUnbound
	}
	ctx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	a, err := s.insightWorkspaceAccess(ctx, openID)
	if err != nil {
		return nil, err
	}
	var nodes []InsightWorkspaceNode
	if top {
		nodes = a.topLevel()
	} else {
		var dir InsightWorkspaceNode
		if source == "wiki" && parent != "" && a.get != nil {
			dir, _, err = a.wikiNode(space, parent)
		} else {
			dir, err = a.traverse(source, space, parent)
		}
		if err == nil && (dir.Kind != "file") {
			if err = a.check(); err == nil {
				nodes, err = a.directoryPages(dir, 4, insightWorkspaceMaxEntries)
			}
		} else if err == nil {
			err = errors.New("该工作区资料没有可下钻的目录")
		}
	}
	if currentErr := a.check(); currentErr != nil {
		return nil, currentErr
	}
	if err != nil {
		return nil, err
	}
	for i := range nodes {
		nodes[i] = a.sanitizeNode(nodes[i])
	}
	return nodes, nil
}

func (a *insightWorkspaceAccess) topLevel() []InsightWorkspaceNode {
	out := make([]InsightWorkspaceNode, 0, min(insightWorkspaceMaxEntries, len(a.links)))
	var dirs []InsightWorkspaceNode
	for _, link := range a.links {
		if len(out) == insightWorkspaceMaxEntries {
			break
		}
		n := insightWorkspaceEntry(link)
		if insightWorkspaceRoot(link) && len(dirs) < insightWorkspaceTopFolders {
			dirs = append(dirs, n)
		}
		out = append(out, n)
	}
	for _, dir := range dirs {
		if len(out) == insightWorkspaceMaxEntries || a.ctx.Err() != nil || a.check() != nil {
			break
		}
		switch {
		case dir.Source == "drive":
			dir.SpaceID = ""
		case dir.Kind == "space":
			dir.Token = ""
		case a.get != nil:
			resolved, _, err := a.wikiNode(dir.SpaceID, dir.Token)
			if err != nil || !resolved.Expandable {
				continue
			}
			dir.SpaceID = resolved.SpaceID
		case dir.SpaceID == "":
			continue
		}
		nodes, err := a.directoryPages(dir, 1, insightWorkspaceMaxEntries-len(out))
		if err == nil {
			out = append(out, nodes...)
		}
	}
	return out
}

func (s *WorkbenchService) ReadInsightWorkspaceFile(ctx context.Context, openID, source, token, spaceID string) (InsightWorkspaceFileContent, error) {
	if token == "" || !validInsightWorkspaceTarget(source, spaceID, token) {
		return InsightWorkspaceFileContent{}, errInsightWorkspaceUnbound
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	a, err := s.insightWorkspaceAccess(ctx, openID)
	if err != nil {
		return InsightWorkspaceFileContent{}, err
	}
	var n InsightWorkspaceNode
	var wiki memoryWikiNode
	if source == "wiki" && a.get != nil {
		n, wiki, err = a.wikiNode(spaceID, token)
	} else {
		n, err = a.traverse(source, spaceID, token)
	}
	if currentErr := a.check(); currentErr != nil {
		return InsightWorkspaceFileContent{}, currentErr
	}
	if err != nil {
		return InsightWorkspaceFileContent{}, err
	}
	if err := ctx.Err(); err != nil {
		return InsightWorkspaceFileContent{}, errInsightWorkspaceRead
	}
	n = a.sanitizeNode(n)
	if n.Token != token {
		return InsightWorkspaceFileContent{}, errInsightWorkspaceUnbound
	}
	if n.ObjType != "docx" || n.Kind == "folder" {
		objType := n.ObjType
		if objType == "" {
			objType = n.Kind
		}
		return InsightWorkspaceFileContent{}, fmt.Errorf("暂仅支持读取飞书云文档（docx）正文，当前节点类型为 %s", objType)
	}
	text := "演示模式下的工作区文档示例。"
	if a.get != nil {
		doc := token
		if source == "wiki" {
			doc = wiki.ObjToken
		}
		text, _, err = memoryDocText(a.get, doc)
		if err == nil && source == "wiki" {
			_, current, currentErr := a.wikiNode(wiki.SpaceID, token)
			if currentErr != nil || current.Parent != wiki.Parent || current.ObjType != wiki.ObjType || current.ObjToken != wiki.ObjToken {
				err = errInsightWorkspaceUnbound
			}
		}
	}
	if currentErr := a.check(); currentErr != nil {
		return InsightWorkspaceFileContent{}, currentErr
	}
	if err != nil {
		return InsightWorkspaceFileContent{}, errInsightWorkspaceRead
	}
	clean := a.safeText(text, insightWorkspaceTextLimit)
	truncated := utf8.RuneCountInString(clean) > insightWorkspaceTextLimit
	if truncated {
		clean = InsightTrimRunes(clean, insightWorkspaceTextLimit-1) + "…"
	}
	if n.URL == "" && source == "drive" {
		n.URL = "https://www.feishu.cn/docx/" + token
	}
	return InsightWorkspaceFileContent{Title: n.Name, Source: source, Token: n.Token, URL: n.URL, Text: clean, Truncated: truncated}, nil
}
