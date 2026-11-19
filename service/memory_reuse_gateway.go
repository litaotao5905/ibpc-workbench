package service

import (
	"context"
	"errors"

	"ibpc-workbench/feishu"
	"ibpc-workbench/knowledge"
)

// memoryKnowledgeGateway retains the normal search entry point and exposes
// the live authority used by project memory.
type memoryKnowledgeGateway struct {
	knowledge.Searcher
	authority memoryKnowledgeAuthority
}

func memoryOAuthFailed(ctx context.Context, err error) bool {
	return ctx.Err() == nil && (errors.Is(err, feishu.ErrUserAuthRequired) || errors.Is(err, feishu.ErrUserAuthExpired))
}

func (g memoryKnowledgeGateway) authorizeReuse(ctx context.Context, projectID string, who Actor, feature MemoryFeature) (string, error) {
	workbench := g.authority.service
	if projectID != g.authority.projectID {
		return "", ErrMemoryDenied
	}
	client, auth := workbench.memoryPersonalClient(ctx, who)
	if client == nil {
		return "", ErrMemoryOAuth
	}
	// A live identity check also covers misses and local background files,
	// where a successful read alone cannot establish a valid Feishu grant.
	var identity struct {
		OpenID string `json:"open_id"`
	}
	err := memoryReadFeishu(memoryPersonalGET(ctx, client), "/open-apis/authen/v1/user_info", &identity)
	if memoryOAuthFailed(ctx, err) || !workbench.memoryPersonalClientCurrent(who, auth) {
		return "", ErrMemoryOAuth
	}
	if err != nil || identity.OpenID == "" {
		return "", ErrMemoryUnverified
	}
	if identity.OpenID != who.OpenID {
		return "", ErrMemoryOAuth
	}
	grant, err := g.authority.Authorize(ctx, projectID, who.OpenID, string(feature))
	if err != nil || grant == "" {
		return "", ErrMemoryDenied
	}
	return grant, nil
}

func (g memoryKnowledgeGateway) additionalDiscoverySources() bool {
	workbench := g.authority.service
	project := workbench.GetProject(g.authority.projectID)
	chat, _ := workbench.ProjectChat(project)
	return chat != "" || len(memoryWikiRoots(project)) != 0
}
