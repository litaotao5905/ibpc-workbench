package api

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/gorilla/websocket"
	"ibpc-workbench/model"
	"ibpc-workbench/service"
)

var localBridgeUpgrader = websocket.Upgrader{HandshakeTimeout: 5 * time.Second}

func (h *Handler) handleLocalBridgePair(w http.ResponseWriter, r *http.Request) {
	owner := service.ActorFromUser(userFrom(r)).OpenID
	h.bridgeCredentials.Lock()
	defer h.bridgeCredentials.Unlock()
	device, token, evicted, err := h.svc.IssueLocalBridge(owner)
	if err != nil {
		bridgeJSONError(w, 500, "BRIDGE_ERROR", "无法签发本机小程序凭据")
		return
	}
	for _, removed := range evicted {
		h.bridgeHub.Remove(owner, removed.ID, nil)
	}
	w.Header().Set("Cache-Control", "private, no-store")
	h.json(w, 200, map[string]string{"bridge_id": device.ID, "token": token})
}

func (h *Handler) handleLocalBridgeStatus(w http.ResponseWriter, r *http.Request) {
	bridges := h.bridgeHub.Status(service.ActorFromUser(userFrom(r)).OpenID)
	w.Header().Set("Cache-Control", "private, no-store")
	h.json(w, 200, map[string]any{"connected": len(bridges) != 0, "bridges": bridges})
}

func (h *Handler) handleLocalBridgeTunnel(w http.ResponseWriter, r *http.Request) {
	id := r.Header.Get("X-IBPC-Bridge-ID")
	token, bearer := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	if !bearer || !bridgeIDQuery.MatchString(id) || !bridgeTokenQuery.MatchString(token) {
		bridgeJSONError(w, 401, "UNAUTHORIZED", "本机小程序凭据无效")
		return
	}
	h.bridgeCredentials.Lock()
	owner, device := h.svc.AuthenticateLocalBridge(id, token)
	if owner == "" {
		h.bridgeCredentials.Unlock()
		bridgeJSONError(w, 401, "UNAUTHORIZED", "本机小程序凭据无效")
		return
	}
	conn, err := localBridgeUpgrader.Upgrade(w, r, nil)
	if err != nil {
		h.bridgeCredentials.Unlock()
		return
	}
	name := strings.TrimSpace(r.Header.Get("X-IBPC-Bridge-Name"))
	if name == "" || len(name) > 256 {
		name = device.Name
	}
	info := service.LocalBridgeStatus{
		ID: id, Name: name, OS: r.Header.Get("X-IBPC-Bridge-OS"),
		Arch: r.Header.Get("X-IBPC-Bridge-Arch"), ConnectedAt: time.Now(),
	}
	tunnel := h.bridgeHub.Register(owner, info, conn)
	h.bridgeCredentials.Unlock()
	defer h.bridgeHub.Remove(owner, id, tunnel)
	_ = h.svc.TouchLocalBridge(owner, id, info.ConnectedAt)
	tunnel.Serve()
}

func (h *Handler) handleLocalBridgeRPC(w http.ResponseWriter, r *http.Request) {
	var req struct {
		model.LocalBridgeRequest
		BridgeID string `json:"bridge_id"`
	}
	w.Header().Set("Cache-Control", "private, no-store")
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20))
	if err := dec.Decode(&req); err != nil || dec.Decode(new(any)) != io.EOF {
		bridgeJSONError(w, 400, "BAD_REQUEST", "无效的 JSON 请求")
		return
	}
	projectID := "default"
	if h.project != nil {
		projectID = h.project.ID
	}
	if req.Project == "" || len(req.Project) > 256 || req.Project != projectID {
		bridgeJSONError(w, 400, "INVALID_PROJECT", "请选择当前项目")
		return
	}
	if req.Offset < 0 || req.Limit < 0 || (req.BridgeID != "" && !bridgeIDQuery.MatchString(req.BridgeID)) {
		bridgeJSONError(w, 400, "BAD_REQUEST", "无效的本地工作区参数")
		return
	}
	timeout := 30 * time.Second
	switch req.Op {
	case "pick_root":
		timeout = 5 * time.Minute
	case "ping", "list_roots", "remove_root", "list_dir", "read_file", "open_file":
	default:
		bridgeJSONError(w, 400, "UNKNOWN_OPERATION", "未知本地工作区操作")
		return
	}
	owner := service.ActorFromUser(userFrom(r)).OpenID
	tunnel := h.bridgeHub.Get(owner, req.BridgeID)
	if tunnel == nil {
		bridgeJSONError(w, 503, "BRIDGE_OFFLINE", service.ErrLocalBridgeOffline.Error())
		return
	}
	_ = http.NewResponseController(w).SetWriteDeadline(time.Now().Add(timeout + 5*time.Second))
	ctx, cancel := context.WithTimeout(r.Context(), timeout)
	defer cancel()
	result, err := tunnel.Call(ctx, req.LocalBridgeRequest)
	switch {
	case err == nil:
		h.json(w, 200, result)
	case r.Context().Err() != nil:
		return
	case errors.Is(err, context.DeadlineExceeded):
		bridgeJSONError(w, 504, "TIMEOUT", "本地工作区请求超时，请重试")
	case errors.Is(err, service.ErrLocalBridgeOffline):
		bridgeJSONError(w, 503, "BRIDGE_OFFLINE", err.Error())
	default:
		bridgeJSONError(w, 502, "BRIDGE_ERROR", err.Error())
	}
}
