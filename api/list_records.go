package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"path/filepath"
	"strings"
	"time"

	"ibpc-workbench/service"
)

func (h *Handler) handleNewListRecord(w http.ResponseWriter, r *http.Request, id string) {
	if r.Method != http.MethodPost {
		h.error(w, http.StatusMethodNotAllowed, "Method not allowed")
		return
	}
	var req struct {
		Fields      map[string]string `json:"fields"`
		ClientToken string            `json:"client_token"`
	}
	files, err := readListAttachments(w, r)
	if err == nil && r.MultipartForm != nil {
		defer r.MultipartForm.RemoveAll()
		req.ClientToken = r.FormValue("client_token")
		err = json.Unmarshal([]byte(r.FormValue("fields")), &req.Fields)
	} else if err == nil {
		err = json.NewDecoder(r.Body).Decode(&req)
	}
	if err != nil {
		h.listRecordError(w, fmt.Errorf("%w：%v", service.ErrListRecordInput, err))
		return
	}
	var attachmentField string
	if r.MultipartForm != nil {
		attachmentField = r.FormValue("attachment_field")
	}
	if u := userFrom(r); u != nil && !h.svc.ViewerScopeMockMode() {
		visible, scopeErr := h.svc.ViewerSourceSnapshotUnderActor(u.OpenID, id)
		if scopeErr != nil {
			h.viewerScopeError(w, scopeErr)
			return
		}
		allowed := map[string]bool{}
		for _, field := range visible.Fields {
			allowed[field.Name] = true
		}
		for name := range req.Fields {
			if !allowed[name] {
				h.error(w, 403, "无权新增该字段")
				return
			}
		}
		if attachmentField != "" && !allowed[attachmentField] {
			h.error(w, 403, "无权上传到该字段")
			return
		}
	}
	record, err := h.svc.CreateListRecordWithAttachments(id, req.ClientToken, req.Fields, attachmentField, files)
	if err != nil {
		h.listRecordError(w, err)
		return
	}
	h.json(w, http.StatusCreated, map[string]any{"code": 0, "msg": "条目已创建并同步飞书", "data": map[string]any{"record": record}})
}

func (h *Handler) handleListAIAssist(w http.ResponseWriter, r *http.Request, id string) {
	if r.Method != http.MethodPost {
		h.error(w, http.StatusMethodNotAllowed, "Method not allowed")
		return
	}
	var req struct {
		Text    string                `json:"text"`
		History []service.ChatMessage `json:"history"`
	}
	files, err := readListAttachments(w, r)
	if err == nil && r.MultipartForm != nil {
		defer r.MultipartForm.RemoveAll()
		req.Text = r.FormValue("text")
		if raw := r.FormValue("history"); raw != "" {
			err = json.Unmarshal([]byte(raw), &req.History)
		}
	} else if err == nil {
		err = json.NewDecoder(r.Body).Decode(&req)
	}
	if err != nil {
		h.listRecordError(w, fmt.Errorf("%w：%v", service.ErrListRecordInput, err))
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 170*time.Second)
	defer cancel()
	var res service.AssistListResult
	if u := userFrom(r); u != nil && !h.svc.ViewerScopeMockMode() {
		res, err = h.svc.AssistListRecordRichForViewer(ctx, u.OpenID, id, req.Text, files, req.History...)
	} else {
		res, err = h.svc.AssistListRecordRichWithAttachments(ctx, id, req.Text, files, req.History...)
	}
	if err != nil {
		if errors.Is(err, service.ErrViewerAuthRequired) || errors.Is(err, service.ErrViewerDataUnavailable) {
			h.viewerScopeError(w, err)
			return
		}
		h.listRecordError(w, err)
		return
	}
	data := map[string]any{"fields": res.Fields}
	if res.Reply != "" {
		data["reply"] = res.Reply
	}
	h.json(w, http.StatusOK, map[string]any{"code": 0, "data": data})
}

func isNewListRecordPath(path string) bool {
	rest, ok := strings.CutPrefix(path, "/api/lists/")
	id, action, found := strings.Cut(strings.Trim(rest, "/"), "/")
	return ok && found && id != "" && (action == "records" || action == "ai-assist" || action == "ticket-agent")
}

func readListAttachments(w http.ResponseWriter, r *http.Request) ([]service.ListAttachment, error) {
	media, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if media != "multipart/form-data" {
		return nil, nil
	}
	r.Body = http.MaxBytesReader(w, r.Body, service.MaxListAttachmentBytes+(1<<20))
	if err := r.ParseMultipartForm(1 << 20); err != nil {
		return nil, fmt.Errorf("附件格式无效或超过 20 MB：%w", err)
	}
	cleanup := true
	defer func() {
		if cleanup {
			_ = r.MultipartForm.RemoveAll()
		}
	}()
	headers := r.MultipartForm.File["attachments"]
	if len(headers) > service.MaxListAttachments {
		return nil, errors.New("最多添加 5 个附件")
	}
	var total int64
	files := make([]service.ListAttachment, 0, len(headers))
	for _, header := range headers {
		total += header.Size
		if header.Size == 0 || total > service.MaxListAttachmentBytes {
			return nil, errors.New("附件不能为空，合计不能超过 20 MB")
		}
		f, err := header.Open()
		if err != nil {
			return nil, err
		}
		data, err := io.ReadAll(io.LimitReader(f, header.Size+1))
		_ = f.Close()
		if err != nil || int64(len(data)) != header.Size {
			return nil, errors.New("读取附件失败")
		}
		files = append(files, service.ListAttachment{Name: filepath.Base(header.Filename), Data: data})
	}
	cleanup = false
	return files, nil
}

func (h *Handler) listRecordError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, service.ErrListNotFound):
		h.error(w, http.StatusNotFound, err.Error())
	case errors.Is(err, service.ErrListNotEditable):
		h.error(w, http.StatusForbidden, err.Error())
	case errors.Is(err, service.ErrListRecordInput), errors.Is(err, service.ErrListRecordOffline), errors.Is(err, service.ErrAINotConfigured):
		h.error(w, http.StatusBadRequest, err.Error())
	default:
		h.serviceError(w, http.StatusBadGateway, "", err)
	}
}
