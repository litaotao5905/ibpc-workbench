package api

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"time"

	"ibpc-workbench/service"
)

func memoryDecode(r *http.Request, dst any) error {
	if r.Body == nil {
		return service.ErrMemoryInvalid
	}
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()
	if err := dec.Decode(dst); err != nil {
		return service.ErrMemoryInvalid
	}
	if err := dec.Decode(new(any)); err != io.EOF {
		return service.ErrMemoryInvalid
	}
	return nil
}

func (h *Handler) handleMemory(w http.ResponseWriter, r *http.Request) {
	// Bound source verification so the handler can reply within the server's
	// write timeout if Feishu or the knowledge gateway is slow.
	ctx, cancel := context.WithTimeout(r.Context(), 24*time.Second)
	defer cancel()
	r = r.WithContext(ctx)
	w.Header().Set("Cache-Control", "private, no-store")
	w.Header().Add("Vary", "Cookie")
	w.Header().Add("Vary", "X-Workbench-Project")
	mem := h.svc.Memory()
	who := service.ActorFromUser(userFrom(r))
	parts := strings.Split(strings.TrimPrefix(r.URL.Path, "/api/memory/"), "/")

	var value any
	var err error
	switch parts[0] {
	case "project":
		value, err = memoryProjectRequest(r, mem, who, parts[1:])
	case "personal":
		value, err = memoryPersonalRequest(r, mem, who, parts[1:])
	case "candidates":
		value, err = memoryCandidateRequest(r, mem, who, parts[1:])
	case "audit":
		if len(parts) != 1 {
			err = service.ErrMemoryMissing
		} else if r.Method != http.MethodGet {
			err = errMemoryMethod
		} else {
			value, err = mem.Audit(who)
		}
	case "reuse":
		value, err = memoryReuseRequest(r, mem, who, parts[1:])
	default:
		err = service.ErrMemoryMissing
	}
	if err != nil {
		if errors.Is(ctx.Err(), context.DeadlineExceeded) {
			h.error(w, http.StatusGatewayTimeout, "来源权限核验超时")
			return
		}
		h.memoryError(w, err)
		return
	}
	h.json(w, http.StatusOK, map[string]any{"code": 0, "data": value})
}

var errMemoryMethod = errors.New("Method not allowed")

func (h *Handler) memoryError(w http.ResponseWriter, err error) {
	var status int
	switch {
	case errors.Is(err, errMemoryMethod):
		status = http.StatusMethodNotAllowed
	case errors.Is(err, service.ErrMemoryDenied), errors.Is(err, service.ErrMemoryOAuth):
		status = http.StatusForbidden
	case errors.Is(err, service.ErrMemoryMissing):
		status = http.StatusNotFound
	case errors.Is(err, service.ErrMemoryConflict), errors.Is(err, service.ErrMemoryUnverified), errors.Is(err, service.ErrMemoryCapacity):
		status = http.StatusConflict
	case errors.Is(err, service.ErrMemoryInvalid), errors.Is(err, service.ErrMemorySensitive):
		status = http.StatusBadRequest
	case errors.Is(err, service.ErrMemoryUnavailable):
		status = http.StatusServiceUnavailable
	default:
		h.error(w, http.StatusInternalServerError, "记忆操作失败")
		return
	}
	h.error(w, status, err.Error())
}

type memoryVersionInput struct {
	Version uint64 `json:"version"`
}

func memoryProjectRequest(r *http.Request, mem *service.MemoryService, who service.Actor, path []string) (any, error) {
	ctx := r.Context()
	if len(path) == 0 {
		switch r.Method {
		case http.MethodGet:
			return mem.ProjectItems(ctx, who)
		case http.MethodPost:
			var in service.MemoryProposal
			if err := memoryDecode(r, &in); err != nil {
				return nil, err
			}
			return mem.Propose(ctx, who, "", in)
		}
		return nil, errMemoryMethod
	}
	if len(path) > 2 || path[0] == "" {
		return nil, service.ErrMemoryMissing
	}
	id := path[0]
	if len(path) == 2 {
		switch path[1] {
		case "sources":
			if r.Method != http.MethodGet {
				return nil, errMemoryMethod
			}
			return mem.ProjectItemSources(ctx, who, id)
		case "confirm", "return", "invalidate":
			if r.Method != http.MethodPost {
				return nil, errMemoryMethod
			}
			var in memoryVersionInput
			if err := memoryDecode(r, &in); err != nil {
				return nil, err
			}
			switch path[1] {
			case "return":
				return mem.ReturnCandidate(ctx, who, id, in.Version)
			case "invalidate":
				return mem.InvalidateMemory(ctx, who, id, in.Version)
			default:
				return mem.Review(ctx, who, id, in.Version)
			}
		default:
			return nil, service.ErrMemoryMissing
		}
	}

	switch r.Method {
	case http.MethodGet:
		return mem.ProjectItem(ctx, who, id)
	case http.MethodPut:
		var in service.MemoryProposal
		if err := memoryDecode(r, &in); err != nil {
			return nil, err
		}
		return mem.Propose(ctx, who, id, in)
	case http.MethodDelete:
		var in memoryVersionInput
		if err := memoryDecode(r, &in); err != nil {
			return nil, err
		}
		return nil, mem.Withdraw(ctx, who, id, in.Version)
	default:
		return nil, errMemoryMethod
	}
}

func memoryPersonalRequest(r *http.Request, mem *service.MemoryService, who service.Actor, path []string) (any, error) {
	ctx := r.Context()
	if len(path) == 1 && path[0] == "policy" {
		switch r.Method {
		case http.MethodGet:
			return mem.PersonalPolicy(ctx, who)
		case http.MethodPut:
			var in service.PersonalMemoryPolicy
			if err := memoryDecode(r, &in); err != nil {
				return nil, err
			}
			return mem.SavePersonalPolicy(ctx, who, in)
		default:
			return nil, errMemoryMethod
		}
	}
	if len(path) > 1 || (len(path) == 1 && path[0] == "") {
		return nil, service.ErrMemoryMissing
	}
	switch {
	case len(path) == 0 && r.Method == http.MethodGet:
		return mem.PersonalItems(ctx, who)
	case len(path) == 0 && r.Method == http.MethodPost, len(path) == 1 && r.Method == http.MethodPut:
		var in service.PersonalMemoryInput
		if err := memoryDecode(r, &in); err != nil {
			return nil, err
		}
		var id string
		if len(path) == 1 {
			id = path[0]
		}
		return mem.SavePersonal(ctx, who, id, in)
	case len(path) == 1 && r.Method == http.MethodDelete:
		var in memoryVersionInput
		if err := memoryDecode(r, &in); err != nil {
			return nil, err
		}
		return nil, mem.DeletePersonal(ctx, who, path[0], in.Version)
	default:
		return nil, errMemoryMethod
	}
}

func memoryCandidateRequest(r *http.Request, mem *service.MemoryService, who service.Actor, path []string) (any, error) {
	if len(path) != 1 || path[0] != "generate" {
		return nil, service.ErrMemoryMissing
	}
	if r.Method != http.MethodPost {
		return nil, errMemoryMethod
	}
	var in service.MemoryCandidateRequest
	if err := memoryDecode(r, &in); err != nil {
		return nil, err
	}
	return mem.GenerateCandidate(r.Context(), who, in)
}

func memoryReuseRequest(r *http.Request, mem *service.MemoryService, who service.Actor, path []string) (any, error) {
	if len(path) != 1 {
		return nil, service.ErrMemoryMissing
	}
	var feature service.MemoryFeature
	switch path[0] {
	case "insights":
		feature = service.MemoryInsightFeature
	case "config-center":
		feature = service.MemoryConfigFeature
	default:
		return nil, service.ErrMemoryMissing
	}
	if r.Method != http.MethodPost {
		return nil, errMemoryMethod
	}
	var in struct {
		Query string `json:"query"`
		Limit int    `json:"limit"`
	}
	if err := memoryDecode(r, &in); err != nil {
		return nil, err
	}
	return mem.Reuse(r.Context(), who, feature, in.Query, in.Limit)
}
