package service

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"sort"
	"strconv"
	"sync"
	"sync/atomic"
	"time"

	"github.com/gorilla/websocket"
	"ibpc-workbench/model"
)

func (s *WorkbenchService) IssueLocalBridge(owner string) (model.LocalBridgeDevice, string, []model.LocalBridgeDevice, error) {
	var random [48]byte
	if _, err := rand.Read(random[:]); err != nil {
		return model.LocalBridgeDevice{}, "", nil, err
	}
	token := hex.EncodeToString(random[16:])
	hash := sha256.Sum256([]byte(token))
	device := model.LocalBridgeDevice{
		ID: hex.EncodeToString(random[:16]), Name: "iBPC Local Bridge",
		SecretHash: hex.EncodeToString(hash[:]), CreatedAt: time.Now(),
	}
	evicted, err := s.accountStore.AddLocalBridgeDevice(owner, device)
	return device, token, evicted, err
}

func (s *WorkbenchService) AuthenticateLocalBridge(id, token string) (string, model.LocalBridgeDevice) {
	return s.accountStore.AuthenticateLocalBridge(id, token)
}

func (s *WorkbenchService) TouchLocalBridge(owner, id string, at time.Time) error {
	return s.accountStore.TouchLocalBridge(owner, id, at)
}

var ErrLocalBridgeOffline = errors.New("本机小程序未连接")

type LocalBridgeStatus struct {
	ID          string    `json:"id"`
	Name        string    `json:"name"`
	OS          string    `json:"os"`
	Arch        string    `json:"arch"`
	ConnectedAt time.Time `json:"connected_at"`
}

type TunnelHub struct {
	mu     sync.RWMutex
	owners map[string]map[string]*LocalBridgeTunnel
}

type LocalBridgeTunnel struct {
	info      LocalBridgeStatus
	conn      *websocket.Conn
	writeLock chan struct{}
	pending   sync.Map
	nextID    atomic.Uint64
	done      chan struct{}
	closeOnce sync.Once
}

type LocalBridgeCall struct {
	ID string `json:"req_id"`
	model.LocalBridgeRequest
}

type LocalBridgeReply struct {
	ID     string          `json:"req_id"`
	Result json.RawMessage `json:"result"`
}

func (h *TunnelHub) Register(owner string, info LocalBridgeStatus, conn *websocket.Conn) *LocalBridgeTunnel {
	t := &LocalBridgeTunnel{info: info, conn: conn, done: make(chan struct{}), writeLock: make(chan struct{}, 1)}
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.owners == nil {
		h.owners = make(map[string]map[string]*LocalBridgeTunnel)
	}
	devices := h.owners[owner]
	if devices == nil {
		devices = make(map[string]*LocalBridgeTunnel)
		h.owners[owner] = devices
	}
	if old := devices[info.ID]; old != nil {
		old.close()
	}
	devices[info.ID] = t
	return t
}

func (h *TunnelHub) Remove(owner, id string, expected *LocalBridgeTunnel) {
	h.mu.Lock()
	defer h.mu.Unlock()
	devices := h.owners[owner]
	if t := devices[id]; t != nil && (expected == nil || t == expected) {
		delete(devices, id)
		if len(devices) == 0 {
			delete(h.owners, owner)
		}
		t.close()
	}
}

func (h *TunnelHub) Status(owner string) []LocalBridgeStatus {
	h.mu.RLock()
	defer h.mu.RUnlock()
	status := make([]LocalBridgeStatus, 0, len(h.owners[owner]))
	for _, t := range h.owners[owner] {
		status = append(status, t.info)
	}
	sort.Slice(status, func(i, j int) bool { return status[i].ConnectedAt.After(status[j].ConnectedAt) })
	return status
}

func (h *TunnelHub) Get(owner, id string) *LocalBridgeTunnel {
	h.mu.RLock()
	defer h.mu.RUnlock()
	devices := h.owners[owner]
	if id != "" {
		return devices[id]
	}
	var newest *LocalBridgeTunnel
	for _, t := range devices {
		if newest == nil || t.info.ConnectedAt.After(newest.info.ConnectedAt) {
			newest = t
		}
	}
	return newest
}

func (t *LocalBridgeTunnel) close() {
	t.closeOnce.Do(func() {
		close(t.done)
		_ = t.conn.Close()
	})
}

func (t *LocalBridgeTunnel) Serve() {
	defer t.close()
	t.conn.SetReadLimit(4 << 20)
	const pongWait = 60 * time.Second
	_ = t.conn.SetReadDeadline(time.Now().Add(pongWait))
	t.conn.SetPongHandler(func(string) error {
		return t.conn.SetReadDeadline(time.Now().Add(pongWait))
	})
	go t.heartbeat()
	for {
		var reply LocalBridgeReply
		if err := t.conn.ReadJSON(&reply); err != nil {
			return
		}
		if waiter, ok := t.pending.LoadAndDelete(reply.ID); ok {
			waiter.(chan json.RawMessage) <- reply.Result
		}
	}
}

func (t *LocalBridgeTunnel) heartbeat() {
	ticker := time.NewTicker(20 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-t.done:
			return
		case <-ticker.C:
			// Gorilla allows WriteControl concurrently with data writes.
			if err := t.conn.WriteControl(websocket.PingMessage, nil, time.Now().Add(5*time.Second)); err != nil {
				t.close()
				return
			}
		}
	}
}

func (t *LocalBridgeTunnel) Call(ctx context.Context, request model.LocalBridgeRequest) (json.RawMessage, error) {
	// This lock lets a caller cancel while another RPC writes to the socket.
	select {
	case t.writeLock <- struct{}{}:
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-t.done:
		return nil, ErrLocalBridgeOffline
	}
	if err := ctx.Err(); err != nil {
		<-t.writeLock
		return nil, err
	}
	id := strconv.FormatUint(t.nextID.Add(1), 10)
	wait := make(chan json.RawMessage, 1)
	t.pending.Store(id, wait)
	defer t.pending.Delete(id)
	deadline := time.Now().Add(5 * time.Second)
	if until, ok := ctx.Deadline(); ok && until.Before(deadline) {
		deadline = until
	}
	_ = t.conn.SetWriteDeadline(deadline)
	err := t.conn.WriteJSON(LocalBridgeCall{ID: id, LocalBridgeRequest: request})
	<-t.writeLock
	if err != nil {
		t.close()
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, ErrLocalBridgeOffline
	}
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-t.done:
		return nil, ErrLocalBridgeOffline
	case result := <-wait:
		if len(result) == 0 || result[0] != '{' {
			return nil, errors.New("本机小程序返回无效响应")
		}
		return result, nil
	}
}
