package service

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"
	"ibpc-workbench/model"
)

func TestLocalBridgeTunnelCanceledCallClearsPending(t *testing.T) {
	hub := &TunnelHub{}
	ready := make(chan *LocalBridgeTunnel, 1)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		upgrader := websocket.Upgrader{}
		conn, err := upgrader.Upgrade(w, r, nil)
		if err != nil {
			t.Error(err)
			return
		}
		tunnel := hub.Register("owner", LocalBridgeStatus{ID: "device"}, conn)
		defer hub.Remove("owner", "device", tunnel)
		ready <- tunnel
		tunnel.Serve()
	}))
	defer server.Close()
	device, _, err := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(server.URL, "http"), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer device.Close()
	var tunnel *LocalBridgeTunnel
	select {
	case tunnel = <-ready:
	case <-time.After(3 * time.Second):
		t.Fatal("tunnel did not register")
	}
	_ = device.SetReadDeadline(time.Now().Add(3 * time.Second))

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() {
		_, err := tunnel.Call(ctx, model.LocalBridgeRequest{Op: "pick_root"})
		done <- err
	}()
	var req LocalBridgeCall
	if err := device.ReadJSON(&req); err != nil {
		t.Fatal(err)
	}
	cancel()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("unexpected cancellation error: %v", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("canceled call did not return")
	}
	if _, ok := tunnel.pending.Load(req.ID); ok {
		t.Fatal("pending call survived cancellation")
	}
	if err := device.WriteJSON(LocalBridgeReply{ID: req.ID, Result: json.RawMessage(`{"ok":true}`)}); err != nil {
		t.Fatal(err)
	}
	next, end := context.WithTimeout(context.Background(), 3*time.Second)
	defer end()
	go func() {
		result, err := tunnel.Call(next, model.LocalBridgeRequest{Op: "ping"})
		if err == nil && string(result) != `{"ok":true,"op":"ping"}` {
			err = errors.New("late reply was routed to the next call")
		}
		done <- err
	}()
	if err := device.ReadJSON(&req); err != nil || req.Op != "ping" {
		t.Fatalf("expected new call, got %+v (%v)", req, err)
	}
	if err := device.WriteJSON(LocalBridgeReply{ID: req.ID, Result: json.RawMessage(`{"ok":true,"op":"ping"}`)}); err != nil {
		t.Fatal(err)
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}
