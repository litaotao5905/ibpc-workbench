package service

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestAIConfigKeyStaysOnSavedOrigin(t *testing.T) {
	svc, _, _ := newMockServiceWithCfg(t)
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { t.Error("unexpected cross-origin request") }))
	defer target.Close()
	original := AIConfigInput{Model: "m", BaseURL: "https://example.com/v1", APIKey: "secret-key"}
	if _, err := svc.SaveAIConfig(testAdmin, original); err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{"", keyHint(original.APIKey), "****"} {
		for _, base := range []string{target.URL, "http://example.com", "https://example.com:8443", "https://elsewhere.example"} {
			in := AIConfigInput{Model: "m", BaseURL: base, APIKey: key}
			merged, err := svc.mergeAIInput(in)
			if err != nil || merged.APIKey != "" {
				t.Fatalf("retained key for %s: %v", base, err)
			}
			if base == target.URL && svc.TestAIConfig(context.Background(), &in).Error == "" {
				t.Fatal("tested with missing key")
			}
		}
		merged, err := svc.mergeAIInput(AIConfigInput{BaseURL: "https://EXAMPLE.COM:443/v2", APIKey: key})
		if err != nil || merged.APIKey != original.APIKey {
			t.Fatal("lost same-origin key", err)
		}
	}
	if view, err := svc.SaveAIConfig(testAdmin, AIConfigInput{BaseURL: target.URL, Model: "m"}); err != nil || view.HasKey {
		t.Fatal("cross-origin save retained key", err)
	}
}
