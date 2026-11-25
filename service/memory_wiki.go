package service

import (
	"context"
	"net/url"
	"slices"
	"strconv"
	"time"

	"ibpc-workbench/feishu"
	"ibpc-workbench/model"
)

const (
	memoryWikiPageBudget = 5
	memoryWikiNodeBudget = 80
	memoryWikiRootBudget = 6
	memoryWikiPageSize   = 20
	memoryWikiTimeBudget = 750 * time.Millisecond
	memoryWikiMaxDepth   = 32
)

type memoryWikiRoot struct {
	space string
	node  string
}

type memoryWikiNode struct {
	SpaceID  string `json:"space_id"`
	Token    string `json:"node_token"`
	Parent   string `json:"parent_node_token"`
	Title    string `json:"title"`
	ObjType  string `json:"obj_type"`
	ObjToken string `json:"obj_token"`
	HasChild bool   `json:"has_child"`
}

func memoryWikiRoots(project *model.Project) []memoryWikiRoot {
	if project == nil {
		return nil
	}
	var roots []memoryWikiRoot
	for _, link := range project.GlobalLinks {
		if !link.IsGlobal || link.Source != "wiki" || (link.SpaceID != "" && !safeMemoryID(link.SpaceID)) {
			continue
		}
		switch {
		case link.Kind == "space" && link.SpaceID != "":
			roots = append(roots, memoryWikiRoot{space: link.SpaceID})
		case link.Kind == "node" && feishu.ValidLinkToken(link.Token):
			roots = append(roots, memoryWikiRoot{space: link.SpaceID, node: link.Token})
		}
	}
	return roots
}

func (s *WorkbenchService) memoryWikiCatalog(ctx context.Context, who Actor, project *model.Project, ids []string) ([]MemorySourceRef, bool) {
	roots := memoryWikiRoots(project)
	if len(roots) == 0 {
		return nil, false
	}
	readContext := ctx
	if len(ids) == 0 {
		var cancel context.CancelFunc
		readContext, cancel = context.WithTimeout(ctx, memoryWikiTimeBudget)
		defer cancel()
	}
	client, auth := s.memoryPersonalClient(readContext, who)
	if client == nil {
		return nil, true
	}
	get := memoryPersonalGET(readContext, client)
	var refs []MemorySourceRef
	partial := false
	add := func(node memoryWikiNode) {
		if node.ObjType == "docx" && feishu.ValidLinkToken(node.ObjToken) {
			refs = append(refs, MemorySourceRef{Kind: MemoryWiki, SourceID: node.Token})
		}
	}
	if len(ids) > 0 {
		// An exact lookup uses the current node and its ancestry directly.
		// A failed lookup never falls back to crawling the rest of the space.
		for _, id := range ids {
			node, err := memoryWikiNodeAt(get, id)
			if err != nil {
				partial = true
				continue
			}
			if _, err := memoryWikiBinding(get, roots, node); err != nil {
				partial = true
				continue
			}
			add(node)
		}
	} else {
		budget := wikiDiscoveryBudget{pages: memoryWikiPageBudget, nodes: memoryWikiNodeBudget}
		partial = len(roots) > memoryWikiRootBudget
		for _, root := range roots[:min(len(roots), memoryWikiRootBudget)] {
			if readContext.Err() != nil || budget.pages == 0 || budget.nodes == 0 {
				partial = true
				break
			}
			if root.node == "" {
				if !memoryWikiSpaceAccessible(get, root.space) {
					partial = true
					continue
				}
			} else {
				node, err := memoryWikiNodeAt(get, root.node)
				if err != nil || (root.space != "" && root.space != node.SpaceID) {
					partial = true
					continue
				}
				budget.nodes--
				add(node)
				if !node.HasChild {
					continue
				}
				root.space = node.SpaceID
			}
			if !memoryWikiDescendants(get, root, &budget, add) {
				partial = true
			}
		}
	}
	if ctx.Err() != nil || !s.memoryPersonalClientCurrent(who, auth) || !slices.Equal(roots, memoryWikiRoots(s.GetProject(project.ID))) {
		return nil, true
	}
	return refs, partial || readContext.Err() != nil
}

type wikiDiscoveryBudget struct {
	pages int
	nodes int
}

func memoryWikiDescendants(get memoryUserGet, root memoryWikiRoot, budget *wikiDiscoveryBudget, add func(memoryWikiNode)) bool {
	type branch struct {
		node  string
		depth int
	}
	queue := []branch{{node: root.node}}
	seen := map[string]bool{root.node: true}
	complete := true
	rootPath := "/open-apis/wiki/v2/spaces/" + url.PathEscape(root.space) + "/nodes"
	for len(queue) > 0 {
		parent := queue[0]
		queue = queue[1:]
		if parent.depth == memoryWikiMaxDepth {
			complete = false
			continue
		}
		q := url.Values{}
		if parent.node != "" {
			q.Set("parent_node_token", parent.node)
		}
		seenPages := make(map[string]bool)
		for {
			if budget.pages == 0 || budget.nodes == 0 {
				return false
			}
			pageSize := min(memoryWikiPageSize, budget.nodes)
			q.Set("page_size", strconv.Itoa(pageSize))
			budget.pages--
			var data struct {
				Items     []memoryWikiNode `json:"items"`
				HasMore   *bool            `json:"has_more"`
				PageToken string           `json:"page_token"`
			}
			if err := memoryReadFeishu(get, rootPath+"?"+q.Encode(), &data); err != nil || data.HasMore == nil || len(data.Items) > pageSize {
				complete = false
				break
			}
			budget.nodes -= len(data.Items)
			for _, node := range data.Items {
				if node.SpaceID != root.space || (parent.node != "" && node.Parent != parent.node) ||
					!feishu.ValidLinkToken(node.Token) || seen[node.Token] {
					complete = false
					continue
				}
				seen[node.Token] = true
				add(node)
				if node.HasChild {
					queue = append(queue, branch{node: node.Token, depth: parent.depth + 1})
				}
			}
			if !*data.HasMore {
				break
			}
			if data.PageToken == "" || len(data.PageToken) > 512 || seenPages[data.PageToken] {
				complete = false
				break
			}
			seenPages[data.PageToken] = true
			q.Set("page_token", data.PageToken)
		}
	}
	return complete
}

func memoryWikiNodeAt(get memoryUserGet, token string) (memoryWikiNode, error) {
	if !feishu.ValidLinkToken(token) {
		return memoryWikiNode{}, ErrMemoryUnverified
	}
	var data struct {
		Node memoryWikiNode `json:"node"`
	}
	q := url.Values{"token": {token}, "obj_type": {"wiki"}}
	if err := memoryReadFeishu(get, "/open-apis/wiki/v2/spaces/get_node?"+q.Encode(), &data); err != nil ||
		data.Node.Token != token || !safeMemoryID(data.Node.SpaceID) ||
		(data.Node.Parent != "" && !feishu.ValidLinkToken(data.Node.Parent)) {
		return memoryWikiNode{}, ErrMemoryUnverified
	}
	return data.Node, nil
}

func memoryWikiSpaceAccessible(get memoryUserGet, space string) bool {
	var data struct {
		Space struct {
			ID string `json:"space_id"`
		} `json:"space"`
	}
	return memoryReadFeishu(get, "/open-apis/wiki/v2/spaces/"+url.PathEscape(space), &data) == nil && data.Space.ID == space
}

func memoryWikiBinding(get memoryUserGet, roots []memoryWikiRoot, node memoryWikiNode) (memoryWikiRoot, error) {
	// Prefer a direct project binding, even when also registered through a space.
	for _, root := range roots {
		if root.node == node.Token && (root.space == "" || root.space == node.SpaceID) {
			return root, nil
		}
	}
	mayHaveAncestor := false
	for _, root := range roots {
		if root.node == "" && root.space == node.SpaceID && memoryWikiSpaceAccessible(get, node.SpaceID) {
			return root, nil
		}
		mayHaveAncestor = mayHaveAncestor || (root.node != "" && (root.space == "" || root.space == node.SpaceID))
	}
	if !mayHaveAncestor {
		return memoryWikiRoot{}, ErrMemoryUnverified
	}
	seen := map[string]bool{node.Token: true}
	for parent := node.Parent; parent != "" && len(seen) <= memoryWikiMaxDepth && !seen[parent]; {
		seen[parent] = true
		ancestor, err := memoryWikiNodeAt(get, parent)
		if err != nil || ancestor.SpaceID != node.SpaceID {
			break
		}
		for _, root := range roots {
			if root.node == ancestor.Token && (root.space == "" || root.space == node.SpaceID) {
				return root, nil
			}
		}
		parent = ancestor.Parent
	}
	return memoryWikiRoot{}, ErrMemoryUnverified
}

func memoryWikiText(get memoryUserGet, project *model.Project, currentProject func() *model.Project, token string) (string, string, error) {
	node, err := memoryWikiNodeAt(get, token)
	if err != nil || node.ObjType != "docx" || !feishu.ValidLinkToken(node.ObjToken) {
		return "", "", ErrMemoryUnverified
	}
	binding, err := memoryWikiBinding(get, memoryWikiRoots(project), node)
	if err != nil {
		return "", "", err
	}
	text, revision, err := memoryDocText(get, node.ObjToken)
	if err != nil {
		return "", "", err
	}
	current, err := memoryWikiNodeAt(get, token)
	if err != nil || current.SpaceID != node.SpaceID || current.Parent != node.Parent || current.ObjType != node.ObjType || current.ObjToken != node.ObjToken {
		return "", "", ErrMemoryUnverified
	}
	currentBinding, err := memoryWikiBinding(get, memoryWikiRoots(currentProject()), current)
	if err != nil || currentBinding != binding {
		return "", "", ErrMemoryUnverified
	}
	// The content index can retain unchanged source records. Authorization is
	// always live, including the raw document endpoint and the Wiki binding.
	return text, node.SpaceID + "\x00" + node.ObjToken + "\x00" + revision, nil
}
