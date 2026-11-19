package service

import (
	"context"
	"net/url"
	"slices"

	"ibpc-workbench/feishu"
	"ibpc-workbench/model"
)

const (
	memoryWikiMaxPages = 12
	memoryWikiMaxDocs  = 8
	memoryWikiMaxDepth = 50
)

type memoryWikiNode struct {
	Space  string `json:"space_id"`
	Token  string `json:"node_token"`
	Object string `json:"obj_token"`
	Kind   string `json:"obj_type"`
	Parent string `json:"parent_node_token"`
	Type   string `json:"node_type"`
	Child  bool   `json:"has_child"`
}

func wikiMemoryRoot(link model.WorkspaceLink) bool {
	return link.IsGlobal && link.Source == "wiki" &&
		((link.Kind == "space" && safeMemoryID(link.SpaceID)) ||
			(link.Kind == "node" && feishu.ValidLinkToken(link.Token)))
}

func memoryWikiGet(get memoryUserGet, token string) (memoryWikiNode, error) {
	if !feishu.ValidLinkToken(token) {
		return memoryWikiNode{}, ErrMemoryUnverified
	}
	q := url.Values{"token": {token}, "obj_type": {"wiki"}}
	var data struct {
		Node memoryWikiNode `json:"node"`
	}
	if err := memoryReadFeishu(get, "/open-apis/wiki/v2/spaces/get_node?"+q.Encode(), &data); err != nil ||
		data.Node.Token != token || !safeMemoryID(data.Node.Space) || data.Node.Type != "origin" {
		return memoryWikiNode{}, ErrMemoryUnverified
	}
	return data.Node, nil
}

func memoryWikiSpace(get memoryUserGet, id string) error {
	var data struct {
		Space struct {
			ID string `json:"space_id"`
		} `json:"space"`
	}
	if !safeMemoryID(id) || memoryReadFeishu(get, "/open-apis/wiki/v2/spaces/"+url.PathEscape(id), &data) != nil ||
		data.Space.ID != id {
		return ErrMemoryUnverified
	}
	return nil
}

// memoryWikiBinding proves the current node is in a registered space or below
// a registered node. Both discovery and remembered IDs are only hints.
func memoryWikiBinding(get memoryUserGet, links []model.WorkspaceLink, node memoryWikiNode) bool {
	var roots []string
	for _, link := range links {
		if !wikiMemoryRoot(link) || (link.SpaceID != "" && link.SpaceID != node.Space) {
			continue
		}
		if link.Kind == "space" && memoryWikiSpace(get, node.Space) == nil {
			return true
		}
		if link.Kind == "node" {
			roots = append(roots, link.Token)
		}
	}
	if len(roots) == 0 {
		return false
	}
	space := node.Space
	seen := make(map[string]bool)
	for depth := 0; depth <= memoryWikiMaxDepth; depth++ {
		if slices.Contains(roots, node.Token) {
			return true
		}
		if seen[node.Token] || node.Parent == "" {
			return false
		}
		seen[node.Token] = true
		parent, err := memoryWikiGet(get, node.Parent)
		if err != nil || parent.Space != space {
			return false
		}
		node = parent
	}
	return false
}

type memoryWikiDir struct {
	space, parent string
	depth         int
}

// Wiki discovery reads only directory pages. Selected nodes are read separately
// with live ACL and document revision checks by ReadMemorySource.
func discoverMemoryWiki(get memoryUserGet, links []model.WorkspaceLink) ([]MemorySourceRef, bool) {
	var roots []memoryWikiDir
	partial := false
	rootCount := 0
	for _, link := range links {
		if !wikiMemoryRoot(link) {
			continue
		}
		if rootCount == memoryWikiMaxPages {
			partial = true
			break
		}
		rootCount++
		if link.Kind == "space" {
			roots = append(roots, memoryWikiDir{space: link.SpaceID})
		} else {
			node, err := memoryWikiGet(get, link.Token)
			if err != nil || (link.SpaceID != "" && link.SpaceID != node.Space) {
				partial = true
				continue
			}
			if node.Child {
				roots = append(roots, memoryWikiDir{space: node.Space, parent: node.Token})
			}
		}
	}
	var refs []MemorySourceRef
	visitedDirs := make(map[memoryWikiDir]bool)
	seenNodes := make(map[string]bool)
	pages := 0
	for len(roots) > 0 {
		dir := roots[0]
		roots = roots[1:]
		key := memoryWikiDir{space: dir.space, parent: dir.parent}
		if visitedDirs[key] {
			continue
		}
		visitedDirs[key] = true
		cursor := ""
		cursors := make(map[string]bool)
		for {
			if pages >= memoryWikiMaxPages {
				return refs, true
			}
			pages++
			data, err := memoryWikiChildren(get, dir, cursor)
			if err != nil {
				partial = true
				break
			}
			for _, node := range data.Nodes {
				if node.Space != dir.space || node.Parent != dir.parent || !feishu.ValidLinkToken(node.Token) ||
					node.Token == dir.parent || node.Type != "origin" {
					continue
				}
				if seenNodes[node.Token] {
					continue
				}
				seenNodes[node.Token] = true
				if node.Kind == "docx" && feishu.ValidLinkToken(node.Object) {
					refs = append(refs, MemorySourceRef{Kind: MemoryWiki, SourceID: node.Token})
					if len(refs) == memoryWikiMaxDocs {
						return refs, true
					}
				}
				if node.Child {
					if dir.depth >= memoryWikiMaxDepth {
						partial = true
					} else {
						roots = append(roots, memoryWikiDir{space: dir.space, parent: node.Token, depth: dir.depth + 1})
					}
				}
			}
			if !*data.More {
				break
			}
			if data.Cursor == "" || cursors[data.Cursor] {
				partial = true
				break
			}
			cursors[data.Cursor] = true
			cursor = data.Cursor
		}
	}
	return refs, partial
}

type memoryWikiPage struct {
	Nodes  []memoryWikiNode `json:"items"`
	More   *bool            `json:"has_more"`
	Cursor string           `json:"page_token"`
}

func memoryWikiChildren(get memoryUserGet, dir memoryWikiDir, cursor string) (memoryWikiPage, error) {
	q := url.Values{"page_size": {"50"}}
	if dir.parent != "" {
		q.Set("parent_node_token", dir.parent)
	}
	if cursor != "" {
		q.Set("page_token", cursor)
	}
	var page memoryWikiPage
	if memoryReadFeishu(get, "/open-apis/wiki/v2/spaces/"+url.PathEscape(dir.space)+"/nodes?"+q.Encode(), &page) != nil ||
		page.More == nil || len(page.Nodes) > 50 || len(page.Cursor) > 1024 {
		return memoryWikiPage{}, ErrMemoryUnverified
	}
	return page, nil
}

func (s *WorkbenchService) memoryWikiDiscovery(ctx context.Context, who Actor, project *model.Project) ([]MemorySourceRef, bool) {
	auth := s.accountStore.GetUserAuthByOpenID(who.OpenID)
	if s.cfg.Snapshot().Server.Mock || auth == nil || auth.OpenID != who.OpenID || (auth.AccessToken == "" && auth.RefreshToken == "") {
		return nil, true
	}
	client := s.client.CloneForActor(auth)
	get := func(path string) ([]byte, error) {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		return client.DoUserRequest("GET", path, nil)
	}
	refs, partial := discoverMemoryWiki(get, project.GlobalLinks)
	current := s.accountStore.GetUserAuthByOpenID(who.OpenID)
	if ctx.Err() != nil || current == nil || current.OpenID != who.OpenID ||
		(current.AccessToken == "" && current.RefreshToken == "") || viewerScopeAuthFingerprint(current) != viewerScopeAuthFingerprint(auth) {
		return nil, true
	}
	return refs, partial
}
