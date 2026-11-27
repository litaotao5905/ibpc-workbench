package storage

import (
	"testing"

	"ibpc-workbench/model"
)

func TestCommPinsDistinguishClearFromUnsetAfterReload(t *testing.T) {
	dir := t.TempDir()
	store, err := NewStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.SaveCommPins("p", "cleared", nil); err != nil {
		t.Fatal(err)
	}
	if err := store.SaveCommPins("p", "configured", []model.UserCommPin{{ChatID: "oc_first"}}); err != nil {
		t.Fatal(err)
	}
	store, err = NewStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	if pins := store.GetCommPins("p", "cleared"); pins == nil || len(pins) != 0 {
		t.Fatalf("cleared = %#v", pins)
	}
	if pins := store.GetCommPins("p", "unset"); pins != nil {
		t.Fatalf("unset = %#v", pins)
	}
	if pins := store.GetCommPins("p", "configured"); len(pins) != 1 || pins[0].ChatID != "oc_first" {
		t.Fatalf("configured = %#v", pins)
	}
}
