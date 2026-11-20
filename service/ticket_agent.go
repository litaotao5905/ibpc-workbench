package service

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"ibpc-workbench/feishu"
	"ibpc-workbench/model"
	"ibpc-workbench/piagent"
)

const ticketMessageLimit = 8000

type ticketScope struct {
	projectID     string
	list          *model.ListDef
	fields        map[string]model.ListField
	orderedFields []model.ListField
	required      []string
	people        map[string]model.PersonOption
	visible       *model.ListCache
	source        [32]byte
	stamp         [32]byte
}

func (s *WorkbenchService) ticketScope(user *model.WorkbenchUser, listID string) (ticketScope, error) {
	project := s.GetProject(s.projectID)
	if user == nil || user.OpenID == "" || !CanAccessProject(project, s.accountStore.UserByOpenID(user.OpenID)) {
		return ticketScope{}, ErrTicketAccess
	}
	def := s.store.GetListDef(listID)
	if def == nil {
		return ticketScope{}, ErrListNotFound
	}
	if !def.Editable {
		return ticketScope{}, ErrListNotEditable
	}
	var auth [32]byte
	if !s.ViewerScopeMockMode() {
		grant := s.personalAuth(user.OpenID)
		if grant == nil || grant.OpenID != user.OpenID {
			return ticketScope{}, ErrViewerAuthRequired
		}
		auth = viewerScopeAuthFingerprint(grant)
	}
	visible, err := s.ticketSourceSnapshot(user.OpenID, def)
	if err != nil {
		return ticketScope{}, err
	}
	current := s.store.GetListDef(listID)
	if current == nil || !current.Editable || viewerScopeSource(current) != viewerScopeSource(def) ||
		!CanAccessProject(s.GetProject(project.ID), s.accountStore.UserByOpenID(user.OpenID)) {
		return ticketScope{}, ErrTicketAccess
	}
	if !s.ViewerScopeMockMode() && viewerScopeAuthFingerprint(s.personalAuth(user.OpenID)) != auth {
		return ticketScope{}, ErrViewerAuthRequired
	}
	if visible == nil || visible.Partial || len(visible.Fields) == 0 {
		return ticketScope{}, ErrViewerDataUnavailable
	}

	scope := ticketScope{
		projectID: project.ID, list: current, visible: visible,
		fields: make(map[string]model.ListField), people: make(map[string]model.PersonOption),
	}
	for _, f := range visible.Fields {
		if ListFieldEditable(f) {
			scope.fields[f.Name] = f
			scope.orderedFields = append(scope.orderedFields, f)
		}
	}
	if len(scope.fields) == 0 {
		return ticketScope{}, ErrListNotEditable
	}
	if _, ok := scope.fields[current.TitleField]; ok {
		scope.required = append(scope.required, current.TitleField)
	} else {
		for _, f := range scope.orderedFields {
			if f.Primary {
				scope.required = append(scope.required, f.Name)
				break
			}
		}
	}
	if _, ok := scope.fields[current.SummaryField]; ok && !slices.Contains(scope.required, current.SummaryField) {
		scope.required = append(scope.required, current.SummaryField)
	}
	scope.people = ticketPeople(scope.orderedFields, visible.Records)
	stamp, err := json.Marshal([]any{viewerScopeSource(current), auth, scope.fields, scope.required, scope.people})
	if err != nil {
		return ticketScope{}, err
	}
	scope.source = sha256.Sum256([]byte(viewerScopeSource(current)))
	scope.stamp = sha256.Sum256(stamp)
	return scope, nil
}

// This is an on-demand read using only the viewer's Feishu token. It bypasses
// cached snapshots and the background sync path, including its alert messages.
func (s *WorkbenchService) ticketSourceSnapshot(openID string, def *model.ListDef) (*model.ListCache, error) {
	if s.ViewerScopeMockMode() {
		cache, _, err := s.ListData(def.ID)
		return cache, err
	}
	if def.AppToken == "" || def.TableID == "" {
		return nil, ErrViewerDataUnavailable
	}
	actor, err := s.actorClientFor(openID)
	if err != nil {
		return nil, err
	}
	fields, records, err := feishu.NewBitableService(actor, s.cfg).FetchGenericTableStream(def.AppToken, def.TableID, def.ViewID, 200, nil)
	switch {
	case errors.Is(err, feishu.ErrUserAuthRequired), errors.Is(err, feishu.ErrUserAuthExpired):
		return nil, ErrViewerAuthRequired
	case viewerScopeExplicitDenial(err):
		return nil, ErrViewerDataUnavailable
	case err != nil:
		return nil, ErrViewerSyncBusy
	default:
		return &model.ListCache{Fields: fields, Records: records}, nil
	}
}

func ticketPeople(fields []model.ListField, records []model.ListRecord) map[string]model.PersonOption {
	people := make(map[string]model.PersonOption)
	for _, field := range fields {
		if cellKind(listFieldAsBitable(field)) != "user" {
			continue
		}
		for _, record := range records {
			ids := record.UserIDs[field.Name]
			for _, id := range ids {
				if !openIDPattern.MatchString(id) {
					continue
				}
				// The display string can only be attributed safely for a single assignee.
				opt := people[id]
				opt.OpenID = id
				if len(ids) == 1 && strings.TrimSpace(record.Fields[field.Name]) != "" {
					opt.Name = record.Fields[field.Name]
				}
				people[id] = opt
			}
		}
	}
	return people
}

func validateTicketRequest(listID string, req TicketAgentRequest, files []ListAttachment) error {
	if req.ClientTurnID != "" && !listRecordToken.MatchString(req.ClientTurnID) {
		return fmt.Errorf("%w：client_turn_id 必须是 UUID", ErrListRecordInput)
	}
	if req.ListID != "" && req.ListID != listID {
		return fmt.Errorf("%w：list_id 与当前清单不一致", ErrListRecordInput)
	}
	if (req.DraftID == "" && req.DraftRevision != 0) ||
		(req.DraftID != "" && (!listRecordToken.MatchString(req.DraftID) || req.DraftRevision < 1)) {
		return fmt.Errorf("%w：草稿编号或版本无效", ErrListRecordInput)
	}
	if utf8.RuneCountInString(req.Message) > ticketMessageLimit || len(req.History) > ticketHistoryLimit || len(req.CurrentFields) > 100 {
		return fmt.Errorf("%w：提单消息、对话或字段超出限制", ErrListRecordInput)
	}
	for _, msg := range req.History {
		if (msg.Role != "user" && msg.Role != "assistant") || utf8.RuneCountInString(msg.Content) > ticketMessageLimit || len(msg.Parts) != 0 {
			return fmt.Errorf("%w：对话内容无效", ErrListRecordInput)
		}
	}
	for _, value := range req.CurrentFields {
		if utf8.RuneCountInString(value) > ticketMessageLimit {
			return fmt.Errorf("%w：字段内容超出限制", ErrListRecordInput)
		}
	}
	return validateListAttachments(files)
}

func (scope ticketScope) normalize(field model.ListField, value string) (string, error) {
	if strings.TrimSpace(value) == "" {
		return "", nil
	}
	_, _, ids, err := listRecordValuesWithDir([]model.ListField{field}, map[string]string{field.Name: value}, true, scope.people)
	if err != nil {
		return "", err
	}
	if cellKind(listFieldAsBitable(field)) != "user" {
		return value, nil
	}
	if len(ids[field.Name]) == 0 {
		return "", fmt.Errorf("请选择可验证的人员")
	}
	picks := make([]map[string]string, 0, len(ids[field.Name]))
	for _, id := range ids[field.Name] {
		person, ok := scope.people[id]
		if !ok {
			return "", fmt.Errorf("无法在本人可见的清单人员中验证此选项")
		}
		picks = append(picks, map[string]string{"id": id, "name": person.Name})
	}
	raw, err := json.Marshal(picks)
	return string(raw), err
}

func (scope ticketScope) reconcile(draft *ticketDraft) bool {
	if draft.Scope == scope.stamp {
		return false
	}
	for name, value := range draft.Fields {
		field, ok := scope.fields[name]
		if !ok || draft.Source != scope.source || value.Source == "ai" {
			delete(draft.Fields, name)
			continue
		}
		if _, err := scope.normalize(field, value.Value); cellKind(listFieldAsBitable(field)) == "user" && err != nil {
			delete(draft.Fields, name)
		}
	}
	draft.Source = scope.source
	draft.Scope = scope.stamp
	draft.History = nil
	draft.Questions = nil
	draft.Reply = ""
	return true
}

func (scope ticketScope) response(draft ticketDraft) TicketAgentResponse {
	res := TicketAgentResponse{
		DraftID: draft.ID, DraftRevision: draft.Revision, Reply: draft.Reply,
		FieldChanges: map[string]string{}, Fields: maps.Clone(draft.Fields),
		Questions: []TicketQuestion{}, Warnings: []TicketWarning{}, Evidence: []TicketEvidence{},
	}
	res.Questions = scope.responseQuestions(draft)
	hasValue := false
	for _, f := range scope.orderedFields {
		v := draft.Fields[f.Name].Value
		if strings.TrimSpace(v) == "" {
			continue
		}
		hasValue = true
		if _, err := scope.normalize(f, v); err != nil {
			res.Warnings = append(res.Warnings, TicketWarning{Code: "invalid_field", Field: f.Name, Message: err.Error()})
		}
	}
	res.ReadyToSubmit = hasValue && len(res.Warnings) == 0 && len(res.Questions) == 0
	return res
}

func (s *WorkbenchService) GetTicketDraft(user *model.WorkbenchUser, listID, id string) (TicketAgentResponse, error) {
	return s.GetTicketTurn(user, listID, id, "")
}

// GetTicketTurn can locate the first draft after the client loses its POST response.
func (s *WorkbenchService) GetTicketTurn(user *model.WorkbenchUser, listID, id, turnID string) (TicketAgentResponse, error) {
	if (id != "" && !listRecordToken.MatchString(id)) ||
		(turnID != "" && !listRecordToken.MatchString(turnID)) || (id == "" && turnID == "") {
		return TicketAgentResponse{}, ErrTicketDraftNotFound
	}
	scope, err := s.ticketScope(user, listID)
	if err != nil {
		return TicketAgentResponse{}, err
	}
	path := s.ticketDraftPath(scope.projectID, user.OpenID, listID)
	return editTicketDraft(path, id, turnID, func(draft *ticketDraft) (TicketAgentResponse, bool, error) {
		if draft.ID == "" || (id != "" && draft.ID != id) {
			return TicketAgentResponse{}, false, ErrTicketDraftNotFound
		}
		if _, exists := draft.Turns[turnID]; turnID != "" && !exists {
			return TicketAgentResponse{}, false, ErrTicketDraftNotFound
		}
		changed := scope.reconcile(draft)
		if changed {
			draft.Revision++
		}
		if turnID != "" {
			res, changed := scope.recoverTurn(draft, turnID, changed)
			return res, changed, nil
		}
		return scope.response(*draft), changed, nil
	})
}

// editTicketDraft commits a single draft transition with an atomic file replacement.
// A known turn ID takes precedence so a repeated first POST can find its draft.
func editTicketDraft(path, id, turnID string, edit func(*ticketDraft) (TicketAgentResponse, bool, error)) (TicketAgentResponse, error) {
	ticketDraftMu.Lock()
	defer ticketDraftMu.Unlock()
	drafts, err := readTicketDrafts(path)
	if err != nil {
		return TicketAgentResponse{}, err
	}
	if turnID != "" {
		for _, d := range drafts {
			if _, ok := d.Turns[turnID]; ok {
				id = d.ID
				break
			}
		}
	}
	var draft ticketDraft
	if id != "" {
		draft, err = findTicketDraft(drafts, id)
		if err != nil {
			return TicketAgentResponse{}, err
		}
	}
	res, changed, editErr := edit(&draft)
	if changed {
		if err := writeTicketDraft(path, drafts, draft); err != nil {
			return TicketAgentResponse{}, err
		}
	}
	return res, editErr
}

// RunTicketTurn reserves a revision before calling Pi. A competing turn or manual edit
// can advance the draft while the model runs; the old proposal then loses its revision.
func (s *WorkbenchService) RunTicketTurn(ctx context.Context, user *model.WorkbenchUser, listID string, req TicketAgentRequest, files []ListAttachment) (TicketAgentResponse, error) {
	return s.runTicketTurn(ctx, user, listID, req, files, s.RunPiAgent, s.ticketScope)
}

func (s *WorkbenchService) runTicketTurn(ctx context.Context, user *model.WorkbenchUser, listID string, req TicketAgentRequest, files []ListAttachment,
	run func(context.Context, PiAgentRequest) (piagent.RunResult, error),
	loadScope func(*model.WorkbenchUser, string) (ticketScope, error),
) (TicketAgentResponse, error) {
	req.Message = strings.TrimSpace(req.Message)
	if err := validateTicketRequest(listID, req, files); err != nil {
		return TicketAgentResponse{}, err
	}
	scope, err := loadScope(user, listID)
	if err != nil {
		return TicketAgentResponse{}, err
	}
	if err := ctx.Err(); err != nil {
		return TicketAgentResponse{}, err
	}
	path := s.ticketDraftPath(scope.projectID, user.OpenID, listID)
	turnID := req.ClientTurnID
	hasModelInput := req.Message != "" || len(files) > 0
	var receipt ticketTurn
	if turnID != "" {
		digest, err := ticketTurnDigest(req, files)
		if err != nil {
			return TicketAgentResponse{}, err
		}
		receipt = ticketTurn{Digest: digest, Scope: scope.stamp, Status: TicketTurnApplied}
	}
	var input ticketDraft
	execute := false
	start, err := editTicketDraft(path, req.DraftID, turnID, func(draft *ticketDraft) (TicketAgentResponse, bool, error) {
		if prior, exists := draft.Turns[turnID]; exists {
			if prior.Digest != receipt.Digest {
				return TicketAgentResponse{}, false, ErrTicketTurnIDReused
			}
			changed := scope.reconcile(draft)
			if changed {
				draft.Revision++
			}
			res, changed := scope.recoverTurn(draft, turnID, changed)
			if res.TurnStatus == TicketTurnConflict {
				return res, changed, ErrTicketDraftConflict
			}
			return res, changed, nil
		}
		// Validate new changes after the receipt lookup, so revoking a field
		// cannot make recovery run the original operation again.
		for name := range req.CurrentFields {
			if _, ok := scope.fields[name]; !ok {
				return TicketAgentResponse{}, false, ErrTicketAccess
			}
		}
		if draft.ID == "" {
			id, err := ticketDraftID()
			if err != nil {
				return TicketAgentResponse{}, false, err
			}
			*draft = ticketDraft{ID: id, Source: scope.source, Scope: scope.stamp, Fields: map[string]TicketField{}}
			draft.addHistory(req.History...)
		} else {
			changed := scope.reconcile(draft)
			manualOnly := !hasModelInput && len(req.CurrentFields) != 0
			if changed || (draft.Revision != req.DraftRevision && !(manualOnly && draft.canApplyManual(req))) {
				if changed {
					draft.Revision++
				}
				res := withTicketTurn(scope.response(*draft), turnID, ticketTurn{Status: TicketTurnConflict})
				return res, changed, ErrTicketDraftConflict
			}
		}
		if turnID != "" && len(draft.Turns) >= ticketTurnsPerDraft {
			return TicketAgentResponse{}, false, fmt.Errorf("%w：本草稿轮次已达上限，请新建草稿", ErrListRecordInput)
		}
		draft.Revision++
		for name, value := range req.CurrentFields {
			if normalized, err := scope.normalize(scope.fields[name], value); err == nil {
				value = normalized
			}
			draft.Fields[name] = TicketField{Value: value, Source: "user", Confirmed: true, ModifiedRevision: draft.Revision}
		}
		if turnID != "" {
			receipt.Revision = draft.Revision
			if hasModelInput {
				receipt.Status = TicketTurnPending
				receipt.Deadline = time.Now().Add(ticketTurnLifetime)
			}
			reserveTicketTurn(draft, turnID, receipt)
		}
		input = *draft
		execute = hasModelInput
		return withTicketTurn(scope.response(*draft), turnID, receipt), true, nil
	})
	if err != nil || !execute {
		return start, err
	}

	if turnID != "" {
		// Once saved, finish within the server's own deadline even when the
		// initiating client disconnects. Retries only observe the reservation.
		var stop context.CancelFunc
		ctx, stop = context.WithDeadline(context.WithoutCancel(ctx), receipt.Deadline)
		defer stop()
		defer func() { stopPendingTicketTurn(path, start.DraftID, turnID, ctx.Err()) }()
	}
	// Reserve time for the final authorization check and the response envelope.
	modelCtx, cancel := context.WithTimeout(ctx, 120*time.Second)
	proposal, runErr := runTicketModel(modelCtx, run, scope, input, req.Message, files)
	if modelErr := modelCtx.Err(); modelErr != nil {
		runErr = modelErr
	}
	cancel()
	if ctx.Err() != nil {
		return TicketAgentResponse{}, ctx.Err()
	}
	// Check membership and source again after the model, before committing or returning its work.
	fresh, err := loadScope(user, listID)
	if err != nil {
		return TicketAgentResponse{}, err
	}
	var evidence []TicketEvidence
	var searchWarning *TicketWarning
	if runErr == nil && proposal.InScope && fresh.stamp == scope.stamp && req.Message != "" {
		evidence, searchWarning = s.ticketSimilar(ctx, fresh, user.OpenID, req.Message)
	}
	if ctx.Err() != nil {
		return TicketAgentResponse{}, ctx.Err()
	}
	return editTicketDraft(path, start.DraftID, "", func(draft *ticketDraft) (TicketAgentResponse, bool, error) {
		if turnID != "" && draft.Turns[turnID].Status != TicketTurnPending {
			return TicketAgentResponse{}, false, context.DeadlineExceeded
		}
		if draft.Revision != start.DraftRevision {
			turn := draft.completeTurn(turnID, TicketTurnConflict)
			view := *draft
			view.Fields = maps.Clone(draft.Fields)
			fresh.reconcile(&view)
			return withTicketTurn(fresh.response(view), turnID, turn), turnID != "", ErrTicketDraftConflict
		}
		if fresh.reconcile(draft) {
			draft.Revision++
			turn := draft.completeTurn(turnID, TicketTurnConflict)
			return withTicketTurn(fresh.response(*draft), turnID, turn), true, ErrTicketDraftConflict
		}
		if runErr != nil {
			res := fresh.response(*draft)
			warning := ticketRunWarning(runErr)
			res.Warnings = append(res.Warnings, warning)
			res.ReadyToSubmit = false
			return withTicketTurn(res, turnID, draft.completeTurn(turnID, TicketTurnRetryable, warning)), turnID != "", nil
		}
		draft.Revision++
		changes, warnings := fresh.applyProposal(draft, proposal, req.Message)
		res := fresh.response(*draft)
		res.FieldChanges = changes
		res.Warnings = append(res.Warnings, warnings...)
		if len(warnings) != 0 {
			res.ReadyToSubmit = false
		}
		if evidence != nil {
			res.Evidence = evidence
		}
		if searchWarning != nil {
			res.Warnings = append(res.Warnings, *searchWarning)
		}
		res.Thinking = buildTicketThinking(fresh, proposal, req.Message, len(files), changes, res.Questions, res.Warnings, res.Evidence, res.ReadyToSubmit)
		return withTicketTurn(res, turnID, draft.completeTurn(turnID, TicketTurnApplied, warnings...)), true, nil
	})
}

func buildTicketThinking(scope ticketScope, proposal ticketProposal, message string, fileCount int, changes map[string]string, questions []TicketQuestion, warnings []TicketWarning, evidence []TicketEvidence, ready bool) string {
	if t := strings.TrimSpace(proposal.Thinking); t != "" {
		return t
	}
	var steps []string
	var inputs []string
	if strings.TrimSpace(message) != "" {
		inputs = append(inputs, "问题描述")
	}
	if fileCount > 0 {
		inputs = append(inputs, fmt.Sprintf("%d 个附件", fileCount))
	}
	if len(inputs) == 0 {
		inputs = append(inputs, "当前表单上下文")
	}
	steps = append(steps, fmt.Sprintf("1. 理解输入：已结合%s解析「%s」共 %d 个可编辑字段的填报要求。", strings.Join(inputs, "与"), scope.list.Name, len(scope.orderedFields)))
	if len(evidence) > 0 {
		steps = append(steps, fmt.Sprintf("2. 检索相似记录：命中 %d 条可参考的历史记录，用于辅助字段归类与核对。", len(evidence)))
	} else {
		steps = append(steps, "2. 检索相似记录：当前无强匹配历史记录，直接按清单字段定义整理。")
	}
	if len(changes) > 0 {
		names := make([]string, 0, len(changes))
		for k := range changes {
			names = append(names, k)
		}
		slices.Sort(names)
		steps = append(steps, fmt.Sprintf("3. 字段填充与校验：已更新「%s」等 %d 个字段；%s", strings.Join(names, "、"), len(changes), ticketThinkingOutcome(questions, warnings, ready)))
	} else {
		steps = append(steps, fmt.Sprintf("3. 字段填充与校验：本轮未新增自动改写字段；%s", ticketThinkingOutcome(questions, warnings, ready)))
	}
	return strings.Join(steps, "\n")
}

func ticketThinkingOutcome(questions []TicketQuestion, warnings []TicketWarning, ready bool) string {
	if len(warnings) > 0 {
		return fmt.Sprintf("发现 %d 条校验提示需核对。", len(warnings))
	}
	if len(questions) > 0 {
		return fmt.Sprintf("仍有 %d 项信息待补充或确认。", len(questions))
	}
	if ready {
		return "必填及格式校验已通过，可核对后保存。"
	}
	return "可继续补充或直接手动微调后保存。"
}
