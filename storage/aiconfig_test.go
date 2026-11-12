package storage

import (
	"testing"

	"ibpc-workbench/model"
)

func TestAIConfig_SaveLoad(t *testing.T) {
	dir := t.TempDir()
	s, err := NewStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	if s.GetAIConfig() != nil {
		t.Fatal("初始应为 nil")
	}
	temp := 0.5
	if _, err := s.SaveAIConfig(model.AIConfig{BaseURL: "https://x/v1", APIKey: "sk-1234", Model: "m", Temperature: &temp, TimeoutSeconds: 30, UpdatedBy: "u"}); err != nil {
		t.Fatal(err)
	}
	got := s.GetAIConfig()
	*got.Temperature = 9
	s2, err := NewStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	c := s2.GetAIConfig()
	if c == nil || c.APIKey != "sk-1234" || c.Model != "m" || *c.Temperature != 0.5 || c.TimeoutSeconds != 30 || c.UpdatedAt.IsZero() {
		t.Fatalf("重新加载不对: %+v", c)
	}
}
