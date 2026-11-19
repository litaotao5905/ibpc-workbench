package service

import (
	"context"
	"encoding/json"
	"errors"
	"net/url"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"ibpc-workbench/feishu"
	"ibpc-workbench/knowledge"
	"ibpc-workbench/model"
)

// MemorySourceCatalog exposes registered source references to A's authority.
// The results only describe project bindings. ReadMemorySource must still
// verify the viewer's source access before a snapshot or citation is returned.
func (s *WorkbenchService) MemorySourceCatalog(ctx context.Context, who Actor, feature MemoryFeature) ([]MemorySourceRef, error) {
	refs, _, err := s.MemorySourceCatalogScoped(ctx, who, feature, knowledge.Scope{})
	return refs, err
}

// MemorySourceCatalogScoped applies source filters before local enumeration or
// remote discovery. Partial means that a Wiki binding could not be fully listed.
// Catalog entries are bindings only, never permission or content proofs.
func (s *WorkbenchService) MemorySourceCatalogScoped(ctx context.Context, who Actor, feature MemoryFeature, scope knowledge.Scope) ([]MemorySourceRef, bool, error) {
	mem := s.Memory()
	project := s.GetProject(mem.projectID)
	if ctx.Err() != nil || project == nil || mem.screen == nil || mem.authorize(who, feature, false) != nil {
		return nil, false, ErrMemoryUnverified
	}
	includes := func(kind MemorySourceKind) bool {
		return len(scope.SourceTypes) == 0 || slices.Contains(scope.SourceTypes, knowledge.SourceType(kind))
	}
	selected := func(id string) bool {
		return len(scope.SourceIDs) == 0 || slices.Contains(scope.SourceIDs, id)
	}
	refs := make([]MemorySourceRef, 0)
	if includes(MemoryBackground) {
		for _, file := range project.BackgroundFiles {
			if selected(file.ID) && validMemoryBackground(file) {
				refs = append(refs, MemorySourceRef{Kind: MemoryBackground, SourceID: file.ID})
			}
		}
	}
	for _, link := range project.GlobalLinks {
		if kind := memoryWorkspaceKind(link); kind != "" && includes(kind) && selected(link.Token) {
			refs = append(refs, MemorySourceRef{Kind: kind, SourceID: link.Token})
		}
	}
	partial := false
	if includes(MemoryWiki) {
		wiki, incomplete := s.memoryWikiCatalog(ctx, who, project, scope.SourceIDs)
		refs = append(refs, wiki...)
		partial = incomplete
	}
	// Use only the locally registered identity of the root. Cached message
	// contents and participant lists are never evidence for the gateway.
	if includes(MemoryConversation) {
		if chat, _ := s.ProjectChat(project); chat != "" {
			add := func(conv *model.Conversation) {
				if conv == nil || conv.ChatID != chat {
					return
				}
				ref := MemorySourceRef{Kind: MemoryConversation, SourceID: conv.ID, RecordID: conv.RootMessageID}
				if validMemoryRef(ref) && feishu.ValidLinkToken(ref.RecordID) {
					refs = append(refs, ref)
				}
			}
			if len(scope.SourceIDs) == 0 {
				for _, conv := range s.store.GetRawConversations() {
					add(conv)
				}
			} else {
				for _, id := range scope.SourceIDs {
					add(s.GetConversation(id))
				}
			}
		}
	}
	slices.SortFunc(refs, func(a, b MemorySourceRef) int {
		if a.Kind != b.Kind {
			return strings.Compare(string(a.Kind), string(b.Kind))
		}
		if a.SourceID != b.SourceID {
			return strings.Compare(a.SourceID, b.SourceID)
		}
		return strings.Compare(a.RecordID, b.RecordID)
	})
	if ctx.Err() != nil || mem.authorize(who, feature, false) != nil {
		return nil, false, ErrMemoryUnverified
	}
	return slices.Compact(refs), partial, nil
}

// ReadMemorySource is a live adapter for A's source authority. A must invoke it
// only after authorizing the calling feature and use its gateway to return
// evidence. The adapter rechecks the workbench grant and never indexes data.
func (s *WorkbenchService) ReadMemorySource(ctx context.Context, who Actor, feature MemoryFeature, ref MemorySourceRef) (knowledge.Chunk, error) {
	mem := s.Memory()
	if ctx.Err() != nil || mem.screen == nil || !validMemoryRef(ref) || mem.authorize(who, feature, false) != nil {
		return knowledge.Chunk{}, ErrMemoryUnverified
	}
	project := s.GetProject(mem.projectID)
	if !memorySourceRegistered(project, ref) {
		return knowledge.Chunk{}, ErrMemoryUnverified
	}
	var text, citation, revision string
	var err error
	if ref.Kind == MemoryBackground {
		text, revision, err = s.memoryBackground(ref.SourceID)
		citation = "/api/project-background/" + ref.SourceID
	} else {
		text, citation, revision, err = s.memoryRemote(ctx, who, project, ref)
	}
	if errors.Is(err, ErrMemoryOAuth) {
		return knowledge.Chunk{}, errors.Join(ErrMemoryUnverified, ErrMemoryOAuth)
	}
	if err != nil || !mem.contentSafe(ctx, who, text) {
		return knowledge.Chunk{}, ErrMemoryUnverified
	}
	currentProject := s.GetProject(mem.projectID)
	if !memorySourceRegistered(currentProject, ref) || mem.authorize(who, feature, false) != nil ||
		(ref.Kind == MemoryWiki && !slices.Equal(memoryWikiRoots(project), memoryWikiRoots(currentProject))) {
		return knowledge.Chunk{}, ErrMemoryUnverified
	}
	record := ref.RecordID
	if record == "" {
		record = ref.SourceID
	}
	return knowledge.Chunk{
		Evidence: knowledge.Evidence{
			Source:   knowledge.Source{ProjectID: mem.projectID, OpenID: who.OpenID, SourceID: ref.SourceID, Type: knowledge.SourceType(ref.Kind)},
			RecordID: record, URL: citation,
			Version: knowledge.Version{Digest: revision},
		},
		Fields: map[string]string{"text": text},
	}, nil
}

func memorySourceRegistered(p *model.Project, ref MemorySourceRef) bool {
	if p == nil {
		return false
	}
	switch ref.Kind {
	case MemoryBackground:
		for _, file := range p.BackgroundFiles {
			if file.ID == ref.SourceID && validMemoryBackground(file) {
				return true
			}
		}
	case MemoryConversation:
		return true // Actual conversation and chat are resolved in this project's service.
	case MemoryWiki:
		return feishu.ValidLinkToken(ref.SourceID) && len(memoryWikiRoots(p)) > 0
	case MemoryDocx:
		for _, link := range p.GlobalLinks {
			if link.Token == ref.SourceID && memoryWorkspaceKind(link) == ref.Kind {
				return true
			}
		}
	}
	return false
}

func memoryWorkspaceKind(link model.WorkspaceLink) MemorySourceKind {
	if !link.IsGlobal || !feishu.ValidLinkToken(link.Token) {
		return ""
	}
	if link.Source == "drive" && link.Kind == "file" && link.ObjType == "docx" {
		return MemoryDocx
	}
	return ""
}

func validMemoryBackground(file model.ProjectBackground) bool {
	if !safeMemoryID(file.ID) {
		return false
	}
	switch strings.ToLower(filepath.Ext(file.Name)) {
	case ".pdf", ".docx", ".md", ".markdown":
		return true
	}
	return false
}

func (s *WorkbenchService) memoryBackground(id string) (string, string, error) {
	file, resource, err := s.ProjectBackgroundFile(id)
	if err != nil || resource == nil {
		return "", "", ErrMemoryUnverified
	}
	var text string
	switch strings.ToLower(filepath.Ext(file.Name)) {
	case ".pdf":
		text, err = backgroundPDFText(resource.Data)
	case ".docx":
		text, err = docxAttachmentText(resource.Data)
	case ".md", ".markdown":
		text = string(resource.Data)
	default:
		return "", "", ErrMemoryUnverified
	}
	if err != nil {
		return "", "", ErrMemoryUnverified
	}
	return text, memoryDigest(resource.Data), nil
}

func (s *WorkbenchService) memoryRemote(ctx context.Context, who Actor, project *model.Project, ref MemorySourceRef) (string, string, string, error) {
	client, auth := s.memoryPersonalClient(ctx, who)
	if client == nil {
		return "", "", "", ErrMemoryOAuth
	}
	var oauthFailed bool
	request := memoryPersonalGET(ctx, client)
	get := func(path string) ([]byte, error) {
		raw, err := request(path)
		oauthFailed = oauthFailed || memoryOAuthFailed(ctx, err)
		return raw, err
	}
	var text, citation, version string
	var err error
	switch ref.Kind {
	case MemoryDocx:
		text, version, err = memoryDocText(get, ref.SourceID)
		citation = "https://www.feishu.cn/docx/" + ref.SourceID
	case MemoryWiki:
		text, version, err = memoryWikiText(get, project, func() *model.Project { return s.GetProject(project.ID) }, ref.SourceID)
		citation = "https://www.feishu.cn/wiki/" + ref.SourceID
	case MemoryConversation:
		chat, _ := s.ProjectChat(project)
		conv := s.GetConversation(ref.SourceID)
		if conv == nil || chat == "" || conv.ChatID != chat || !feishu.ValidLinkToken(conv.RootMessageID) || !feishu.ValidLinkToken(ref.RecordID) {
			return "", "", "", ErrMemoryUnverified
		}
		im := feishu.NewIMService(client, s.cfg)
		isMember := func(chatID string) (bool, error) {
			ok, err := im.IsInChat(chatID)
			oauthFailed = oauthFailed || memoryOAuthFailed(ctx, err)
			return ok, err
		}
		text, version, err = memoryConversationText(get, isMember, chat, conv.RootMessageID, ref.RecordID)
		current := s.GetConversation(ref.SourceID)
		currentChat, _ := s.ProjectChat(s.GetProject(project.ID))
		if current == nil || current.RootMessageID != conv.RootMessageID || current.ChatID != chat || currentChat != chat {
			return "", "", "", ErrMemoryUnverified
		}
		citation = "https://applink.feishu.cn/client/chat/open?chatId=" + url.QueryEscape(chat)
	default:
		return "", "", "", ErrMemoryUnverified
	}
	if oauthFailed || !s.memoryPersonalClientCurrent(who, auth) {
		return "", "", "", ErrMemoryOAuth
	}
	if err != nil || ctx.Err() != nil {
		return "", "", "", ErrMemoryUnverified
	}
	return text, citation, memoryDigest([]byte(version + "\x00" + text)), nil
}

type memoryUserGet func(path string) ([]byte, error)

func (s *WorkbenchService) memoryPersonalClient(ctx context.Context, who Actor) (*feishu.Client, *model.FeishuUserAuth) {
	auth := s.accountStore.GetUserAuthByOpenID(who.OpenID)
	if s.cfg.Snapshot().Server.Mock || auth == nil || auth.OpenID != who.OpenID || (auth.AccessToken == "" && auth.RefreshToken == "") {
		return nil, nil
	}
	return s.client.CloneForMemoryActor(ctx, auth), auth
}

func (s *WorkbenchService) memoryPersonalClientCurrent(who Actor, auth *model.FeishuUserAuth) bool {
	current := s.accountStore.GetUserAuthByOpenID(who.OpenID)
	return current != nil && current.OpenID == who.OpenID && (current.AccessToken != "" || current.RefreshToken != "") &&
		viewerScopeAuthFingerprint(current) == viewerScopeAuthFingerprint(auth)
}

func memoryPersonalGET(ctx context.Context, client *feishu.Client) memoryUserGet {
	return func(path string) ([]byte, error) {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		return client.DoUserRequest("GET", path, nil)
	}
}

func memoryReadFeishu(get memoryUserGet, path string, data any) error {
	raw, err := get(path)
	if err != nil {
		return err
	}
	var envelope struct {
		Code *int            `json:"code"`
		Data json.RawMessage `json:"data"`
	}
	if json.Unmarshal(raw, &envelope) != nil || envelope.Code == nil || *envelope.Code != 0 ||
		json.Unmarshal(envelope.Data, data) != nil {
		return ErrMemoryUnverified
	}
	return nil
}

func memoryDocText(get memoryUserGet, token string) (string, string, error) {
	if !feishu.ValidLinkToken(token) {
		return "", "", ErrMemoryUnverified
	}
	path := "/open-apis/docx/v1/documents/" + url.PathEscape(token)
	before, err := memoryDocRevision(get, path, token)
	if err != nil {
		return "", "", err
	}
	var data struct {
		Content string `json:"content"`
	}
	if err := memoryReadFeishu(get, path+"/raw_content", &data); err != nil {
		return "", "", err
	}
	after, err := memoryDocRevision(get, path, token)
	if err != nil || before != after {
		return "", "", ErrMemoryUnverified
	}
	return data.Content, strconv.FormatInt(before, 10), nil
}

func memoryDocRevision(get memoryUserGet, path, token string) (int64, error) {
	var data struct {
		Document struct {
			ID       string `json:"document_id"`
			Revision int64  `json:"revision_id"`
		} `json:"document"`
	}
	if err := memoryReadFeishu(get, path, &data); err != nil || data.Document.ID != token || data.Document.Revision <= 0 {
		return 0, ErrMemoryUnverified
	}
	return data.Document.Revision, nil
}

type memoryMessage struct {
	ID         string            `json:"message_id"`
	ChatID     string            `json:"chat_id"`
	RootID     string            `json:"root_id"`
	UpperID    string            `json:"upper_message_id"`
	Type       string            `json:"msg_type"`
	UpdateTime string            `json:"update_time"`
	Deleted    bool              `json:"deleted"`
	Mentions   []json.RawMessage `json:"mentions"`
	Body       struct {
		Content string `json:"content"`
	} `json:"body"`
}

func memoryGetMessage(get memoryUserGet, id, chat string) (memoryMessage, error) {
	var data struct {
		Items []memoryMessage `json:"items"`
	}
	err := memoryReadFeishu(get, "/open-apis/im/v1/messages/"+url.PathEscape(id), &data)
	if err != nil || len(data.Items) != 1 {
		return memoryMessage{}, ErrMemoryUnverified
	}
	msg := data.Items[0]
	if msg.ID != id || msg.ChatID != chat || msg.Deleted || msg.UpperID != "" {
		return memoryMessage{}, ErrMemoryUnverified
	}
	return msg, nil
}

func memoryConversationText(get memoryUserGet, isMember func(string) (bool, error), chat, rootID, messageID string) (string, string, error) {
	if ok, err := isMember(chat); err != nil || !ok {
		return "", "", ErrMemoryUnverified
	}
	root, err := memoryGetMessage(get, rootID, chat)
	if err != nil || (root.RootID != "" && root.RootID != rootID) {
		return "", "", ErrMemoryUnverified
	}
	msg := root
	if messageID != rootID {
		msg, err = memoryGetMessage(get, messageID, chat)
		if err != nil || msg.RootID != rootID {
			return "", "", ErrMemoryUnverified
		}
	}
	var body struct {
		Text string `json:"text"`
	}
	if msg.Type != "text" || len(msg.Mentions) != 0 || json.Unmarshal([]byte(msg.Body.Content), &body) != nil {
		return "", "", ErrMemoryUnverified
	}
	if ok, err := isMember(chat); err != nil || !ok {
		return "", "", ErrMemoryUnverified
	}
	return body.Text, chat + "\x00" + rootID + "\x00" + msg.UpdateTime, nil
}

// MemoryKnowledgeFeature gives A the workbench-level feature predicate.
// A still independently holds the source authorization and index.
func MemoryKnowledgeFeature(ctx context.Context, p *model.Project, u *model.WorkbenchUser, feature string) bool {
	return ctx.Err() == nil && memoryProjectGate(p, u, MemoryFeature(feature), false)
}
