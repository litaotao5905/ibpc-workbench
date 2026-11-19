package service

import (
	"context"
	"encoding/json"
	"net/url"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"ibpc-workbench/feishu"
	"ibpc-workbench/knowledge"
	"ibpc-workbench/model"
)

const (
	memoryCatalogConversationLimit = 4
	memoryCatalogSourceLimit       = 12
)

// MemorySourceCatalog exposes registered source references to A's authority.
// The results only describe project bindings. ReadMemorySource must still
// verify the viewer's source access before a snapshot or citation is returned.
func (s *WorkbenchService) MemorySourceCatalog(ctx context.Context, who Actor, feature MemoryFeature) ([]MemorySourceRef, error) {
	mem := s.Memory()
	project := s.GetProject(mem.projectID)
	if ctx.Err() != nil || project == nil || mem.screen == nil || mem.authorize(who, feature, false) != nil {
		return nil, ErrMemoryUnverified
	}
	request := memoryCatalogScope(ctx, mem.projectID, who.OpenID)
	scope := request.scope
	refs := make([]MemorySourceRef, 0)
	add := func(ref MemorySourceRef) {
		if scope.allows(ref) {
			refs = append(refs, ref)
		}
	}
	if scope.allowsKind(MemoryBackground) {
		for _, file := range project.BackgroundFiles {
			if validMemoryBackground(file) {
				add(MemorySourceRef{Kind: MemoryBackground, SourceID: file.ID})
			}
		}
	}
	hasWiki := false
	for _, link := range project.GlobalLinks {
		hasWiki = hasWiki || wikiMemoryRoot(link)
		if kind := memoryWorkspaceKind(link); kind != "" {
			add(MemorySourceRef{Kind: kind, SourceID: link.Token})
		}
	}
	if scope.allowsKind(MemoryConversation) {
		chat, _ := s.ProjectChat(project)
		addConversation := func(conv *model.Conversation) bool {
			if conv == nil || chat == "" || conv.ChatID != chat {
				return false
			}
			ref := MemorySourceRef{Kind: MemoryConversation, SourceID: conv.ID, RecordID: conv.RootMessageID}
			if validMemoryRef(ref) && feishu.ValidLinkToken(conv.RootMessageID) {
				add(ref)
				return true
			}
			return false
		}
		if len(scope.SourceIDs) != 0 {
			for _, id := range scope.SourceIDs {
				addConversation(s.GetConversation(id))
			}
		} else if chat != "" {
			count := 0
			for _, conv := range s.store.GetAllConversations() {
				if count == memoryCatalogConversationLimit {
					request.partial.Store(true)
					break
				}
				if addConversation(conv) {
					count++
				}
			}
		}
	}
	if hasWiki && scope.allowsKind(MemoryWiki) {
		if len(scope.SourceIDs) != 0 {
			// The live adapter proves whether each candidate belongs to a
			// registered space or subtree. No directory walk is needed.
			for _, id := range scope.SourceIDs {
				alreadyRegistered := slices.ContainsFunc(refs, func(ref MemorySourceRef) bool { return ref.SourceID == id })
				if feishu.ValidLinkToken(id) && !alreadyRegistered && s.GetListDef(id) == nil {
					add(MemorySourceRef{Kind: MemoryWiki, SourceID: id})
				}
			}
		} else {
			request.wikiOnce.Do(func() {
				var partial bool
				request.wikiRefs, partial = s.memoryWikiDiscovery(ctx, who, project)
				if partial {
					request.partial.Store(true)
				}
			})
			refs = append(refs, request.wikiRefs...)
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
	current := s.GetProject(mem.projectID)
	if ctx.Err() != nil || current == nil || !current.UpdatedAt.Equal(project.UpdatedAt) || mem.authorize(who, feature, false) != nil {
		return nil, ErrMemoryUnverified
	}
	refs = slices.Compact(refs)
	if len(scope.SourceIDs) == 0 && len(refs) > memoryCatalogSourceLimit {
		request.partial.Store(true)
		refs = refs[:memoryCatalogSourceLimit]
	}
	return refs, nil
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
	if err != nil || !mem.contentSafe(ctx, who, text) ||
		!memorySourceStillRegistered(project, s.GetProject(mem.projectID), ref) || mem.authorize(who, feature, false) != nil {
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
	case MemoryDocx:
		for _, link := range p.GlobalLinks {
			if link.Token == ref.SourceID && memoryWorkspaceKind(link) == ref.Kind {
				return true
			}
		}
	case MemoryWiki:
		return slices.ContainsFunc(p.GlobalLinks, wikiMemoryRoot)
	}
	return false
}

func memorySourceStillRegistered(initial, current *model.Project, ref MemorySourceRef) bool {
	return memorySourceRegistered(current, ref) &&
		(ref.Kind != MemoryWiki || slices.Equal(initial.GlobalLinks, current.GlobalLinks))
}

func memoryWorkspaceKind(link model.WorkspaceLink) MemorySourceKind {
	if !link.IsGlobal || !feishu.ValidLinkToken(link.Token) {
		return ""
	}
	if link.Source == "drive" && link.Kind == "file" && link.ObjType == "docx" {
		return MemoryDocx
	}
	if link.Source == "wiki" && link.Kind == "node" && (link.ObjType == "" || link.ObjType == "docx") {
		return MemoryWiki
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
	auth := s.accountStore.GetUserAuthByOpenID(who.OpenID)
	if s.cfg.Snapshot().Server.Mock || auth == nil || auth.OpenID != who.OpenID || (auth.AccessToken == "" && auth.RefreshToken == "") {
		return "", "", "", ErrMemoryUnverified
	}
	client := s.client.CloneForActor(auth)
	im := feishu.NewIMService(client, s.cfg)
	get := func(path string) ([]byte, error) {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		return client.DoUserRequest("GET", path, nil)
	}
	var text, citation, version string
	var err error
	switch ref.Kind {
	case MemoryDocx:
		text, version, err = memoryDocText(get, ref.SourceID)
		citation = "https://www.feishu.cn/docx/" + ref.SourceID
	case MemoryWiki:
		node, e := memoryWikiGet(get, ref.SourceID)
		if e != nil || node.Kind != "docx" || !feishu.ValidLinkToken(node.Object) || !memoryWikiBinding(get, project.GlobalLinks, node) {
			return "", "", "", ErrMemoryUnverified
		}
		text, version, err = memoryDocText(get, node.Object)
		if err != nil {
			return "", "", "", ErrMemoryUnverified
		}
		fresh, e := memoryWikiGet(get, ref.SourceID)
		currentProject := s.GetProject(project.ID)
		if e != nil || fresh != node || currentProject == nil || !memoryWikiBinding(get, currentProject.GlobalLinks, fresh) {
			return "", "", "", ErrMemoryUnverified
		}
		citation = "https://www.feishu.cn/wiki/" + ref.SourceID
		// Keep existing direct-node versions stable. Include the parent for
		// discovered descendants so a move is seen as a version change.
		version = node.Space + "\x00" + node.Object + "\x00" + version
		if node.Parent != "" {
			version += "\x00" + node.Parent
		}
	case MemoryConversation:
		chat, _ := s.ProjectChat(project)
		conv := s.GetConversation(ref.SourceID)
		if conv == nil || chat == "" || conv.ChatID != chat || !feishu.ValidLinkToken(conv.RootMessageID) || !feishu.ValidLinkToken(ref.RecordID) {
			return "", "", "", ErrMemoryUnverified
		}
		text, version, err = memoryConversationText(get, im.IsInChat, chat, conv.RootMessageID, ref.RecordID)
		current := s.GetConversation(ref.SourceID)
		currentChat, _ := s.ProjectChat(s.GetProject(project.ID))
		if current == nil || current.RootMessageID != conv.RootMessageID || current.ChatID != chat || currentChat != chat {
			return "", "", "", ErrMemoryUnverified
		}
		citation = "https://applink.feishu.cn/client/chat/open?chatId=" + url.QueryEscape(chat)
	default:
		return "", "", "", ErrMemoryUnverified
	}
	current := s.accountStore.GetUserAuthByOpenID(who.OpenID)
	if err != nil || ctx.Err() != nil || current == nil || current.OpenID != who.OpenID ||
		(current.AccessToken == "" && current.RefreshToken == "") || viewerScopeAuthFingerprint(current) != viewerScopeAuthFingerprint(auth) {
		return "", "", "", ErrMemoryUnverified
	}
	return text, citation, memoryDigest([]byte(version + "\x00" + text)), nil
}

type memoryUserGet func(path string) ([]byte, error)

func memoryReadFeishu(get memoryUserGet, path string, data any) error {
	raw, err := get(path)
	if err != nil {
		return ErrMemoryUnverified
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
