package storage

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"testing"
	"time"

	"ibpc-workbench/model"
)

func TestLocalBridgePersistenceAndEviction(t *testing.T) {
	dir := t.TempDir()
	store, err := NewStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().Truncate(time.Second).UTC()
	for i := 0; i <= maxLocalBridgeDevices; i++ {
		token := fmt.Sprintf("%064x", i)
		hash := sha256.Sum256([]byte(token))
		device := model.LocalBridgeDevice{
			ID: fmt.Sprintf("%032x", i), Name: "test", SecretHash: hex.EncodeToString(hash[:]), CreatedAt: now.Add(time.Duration(i) * time.Second),
		}
		evicted, err := store.AddLocalBridgeDevice("owner", device)
		if err != nil {
			t.Fatal(err)
		}
		if i == maxLocalBridgeDevices && (len(evicted) != 1 || evicted[0].ID != fmt.Sprintf("%032x", 0)) {
			t.Fatalf("expected oldest device to be evicted: %+v", evicted)
		}
	}
	id := fmt.Sprintf("%032x", 1)
	token := fmt.Sprintf("%064x", 1)
	if err := store.TouchLocalBridge("owner", id, now); err != nil {
		t.Fatal(err)
	}
	reloaded, err := NewStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	owner, device := reloaded.AuthenticateLocalBridge(id, token)
	if owner != "owner" || device.ID != id || !device.LastSeenAt.Equal(now) {
		t.Fatalf("unexpected persisted device: %q %q %v", owner, device.ID, device.LastSeenAt)
	}
	if owner, _ := reloaded.AuthenticateLocalBridge(id, fmt.Sprintf("%064x", 2)); owner != "" {
		t.Fatal("another device's token authenticated")
	}
	if owner, _ := reloaded.AuthenticateLocalBridge(fmt.Sprintf("%032x", 0), fmt.Sprintf("%064x", 0)); owner != "" {
		t.Fatal("evicted device authenticated after reload")
	}
}
