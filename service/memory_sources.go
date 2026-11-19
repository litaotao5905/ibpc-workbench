package service

import (
	"context"
	"encoding/json"
	"net/url"
	"path/filepath"
	"strings"

	"ibpc-workbench/feishu"
	"ibpc-workbench/knowledge"
	"ibpc-workbench/model"
)

// ReadMemorySource is a live adapter for A's source authority. A must invoke it
// only after authorizing the calling feature and use its gateway to return
// evidence. The adapter rechecks the workbench grant and never indexes data.
func (s *WorkbenchService) ReadMemorySource(ctx context.Context, who Actor, feature MemoryFeature, ref MemorySourceRef) (knowledge.Chunk, error) {
	mem := s.Memory()
	if ctx.Err() != nil || !validMemoryRef(ref) || mem.authorize(who, feature, false) != nil {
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
	current := s.GetProject(mem.projectID)
	if err != nil || !memorySourceRegistered(current, ref) || mem.authorize(who, feature, false) != nil || !mem.contentSafe(ctx, who, text) {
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
			if file.ID == ref.SourceID {
				return true
			}
		}
	case MemoryConversation:
		return true // Actual conversation and chat are resolved in this project's service.
	case MemoryDocx, MemoryWiki:
		for _, link := range p.GlobalLinks {
			if link.Token != ref.SourceID || !link.IsGlobal {
				continue
			}
			if ref.Kind == MemoryDocx && link.Source == "drive" && link.Kind == "file" && link.ObjType == "docx" ||
				ref.Kind == MemoryWiki && link.Source == "wiki" && link.Kind == "node" {
				return true
			}
		}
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
		text, err = memoryDocText(get, ref.SourceID)
		citation = "https://www.feishu.cn/docx/" + ref.SourceID
	case MemoryWiki:
		node, e := im.GetWikiNode(ref.SourceID)
		if e != nil || node.ObjType != "docx" || !feishu.ValidLinkToken(node.ObjToken) {
			return "", "", "", ErrMemoryUnverified
		}
		text, err = memoryDocText(get, node.ObjToken)
		current, e := im.GetWikiNode(ref.SourceID)
		if e != nil || current != node {
			return "", "", "", ErrMemoryUnverified
		}
		citation = "https://www.feishu.cn/wiki/" + ref.SourceID
		version = node.SpaceID + "\x00" + node.ObjToken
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

func memoryDocText(get memoryUserGet, token string) (string, error) {
	if !feishu.ValidLinkToken(token) {
		return "", ErrMemoryUnverified
	}
	var data struct {
		Content string `json:"content"`
	}
	err := memoryReadFeishu(get, "/open-apis/docx/v1/documents/"+url.PathEscape(token)+"/raw_content", &data)
	return data.Content, err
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
