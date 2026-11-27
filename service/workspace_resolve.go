package service

import (
	"errors"
	"strings"

	"ibpc-workbench/feishu"
)

func (s *WorkbenchService) ResolveWorkspaceLink(actor Actor, rawURL, name string) (feishu.WSNode, error) {
	if actor.OpenID == "" {
		return feishu.WSNode{}, ErrNoActor
	}
	node, err := feishu.WorkspaceLinkNode(rawURL)
	if err != nil {
		return feishu.WSNode{}, err
	}
	if s.cfg.Snapshot().Server.Mock {
		node.Name = strings.TrimSpace(name)
		if node.Name == "" {
			node.Name = map[string]string{"folder": "飞书文件夹", "node": "飞书知识库节点", "file": "飞书文件"}[node.Kind]
		}
		if node.Source == "wiki" {
			node.SpaceID, node.ObjType, node.Expandable = "mockspace01", "docx", true
		}
		return node, nil
	}
	im, err := s.actorIMFor(actor.OpenID)
	if errors.Is(err, ErrViewerAuthRequired) {
		return feishu.WSNode{}, feishu.ErrUserAuthRequired
	}
	if err != nil {
		return feishu.WSNode{}, err
	}
	return im.ResolveWorkspaceNode(node, name)
}
