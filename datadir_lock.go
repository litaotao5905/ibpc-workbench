package main

import (
	"os"
	"path/filepath"
)

// Keep the lock file in place so concurrent starters always lock the same inode.
func lockDataDir(dir string) (*os.File, error) {
	if err := os.MkdirAll(dir, 0700); err != nil {
		return nil, err
	}
	return openExclusiveLock(filepath.Join(dir, ".workbench.lock"))
}
