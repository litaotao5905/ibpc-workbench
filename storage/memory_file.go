package storage

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
)

// MemoryFile stores lifecycle state atomically. Its caller serializes reads and writes.
type MemoryFile struct {
	DataDir string
	Project string
}

func (f MemoryFile) path() string {
	return filepath.Join(f.DataDir, "memory", fmt.Sprintf("%x.json", sha256.Sum256([]byte(f.Project))))
}

func (f MemoryFile) Load(dst any) error {
	data, err := os.ReadFile(f.path())
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	return json.Unmarshal(data, dst)
}

func (f MemoryFile) Save(src any) error {
	data, err := json.Marshal(src)
	if err != nil {
		return err
	}
	path := f.path()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	return writeFileAtomic(path, data, 0o600)
}
