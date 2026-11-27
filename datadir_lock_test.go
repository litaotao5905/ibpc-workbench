package main

import (
	"os"
	"os/exec"
	"testing"
)

func TestDataDirLockAcrossProcesses(t *testing.T) {
	if dir := os.Getenv("IBPC_TEST_LOCK_DIR"); dir != "" {
		f, err := lockDataDir(dir)
		if err == nil {
			f.Close()
			t.Fatal("child acquired live lock")
		}
		return
	}
	dir := t.TempDir()
	f, err := lockDataDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(os.Args[0], "-test.run=^TestDataDirLockAcrossProcesses$")
	cmd.Env = append(os.Environ(), "IBPC_TEST_LOCK_DIR="+dir)
	out, err := cmd.CombinedOutput()
	if err != nil {
		f.Close()
		t.Fatalf("%s: %v", out, err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	again, err := lockDataDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	again.Close()
}
