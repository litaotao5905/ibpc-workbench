package storage

import (
	"testing"

	"ibpc-workbench/model"
)

func TestProxyConfigPersistenceAndCopies(t *testing.T) {
	dir := t.TempDir()
	store, err := NewStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	if store.GetProxyConfig() != nil {
		t.Fatal("new store has a proxy config")
	}
	want := "https://proxy.example:8443"
	saved, err := store.SaveProxyConfig(model.ProxyConfig{Enabled: true, Scope: "global", ProxyURL: want, UpdatedBy: "admin"})
	if err != nil {
		t.Fatal(err)
	}
	saved.ProxyURL = "changed"
	copy := store.GetProxyConfig()
	copy.Enabled = false
	reopened, err := NewStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range []*Store{store, reopened} {
		cfg := s.GetProxyConfig()
		if cfg == nil || !cfg.Enabled || cfg.ProxyURL != want || cfg.Scope != "global" || cfg.UpdatedAt.IsZero() || cfg.UpdatedBy != "admin" {
			t.Fatalf("unexpected stored config: %+v", cfg)
		}
	}
}
