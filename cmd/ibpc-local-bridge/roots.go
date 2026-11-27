package main

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
)

type bridge struct {
	home   string
	config string
}

type savedRoot struct {
	ID   string `json:"id"`
	Path string `json:"path"`
}

type rootInfo struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	Hint string `json:"path_hint"`
}

type roots map[string][]savedRoot

var errUnsafe = errors.New("此路径不允许访问")

func within(root, path string) bool {
	rel, err := filepath.Rel(root, path)
	return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(os.PathSeparator))
}

func (b bridge) checkRoot(path string) error {
	home, err := filepath.EvalSymlinks(b.home)
	if err != nil {
		return err
	}
	if within(path, home) || path == filepath.VolumeName(path)+string(os.PathSeparator) ||
		(runtime.GOOS == "windows" && strings.HasPrefix(path, `\\`)) {
		return errUnsafe
	}
	protected := []string{"/Users", "/System", "/home", "/etc", "/private/etc", "/root",
		"/proc", "/sys", "/dev", "/boot", "/Library", "/private/var/root",
		filepath.Join(filepath.VolumeName(home)+string(os.PathSeparator), "Users"),
		filepath.Join(filepath.VolumeName(home)+string(os.PathSeparator), "Windows"),
		filepath.Join(filepath.VolumeName(home)+string(os.PathSeparator), "ProgramData"),
	}
	for _, name := range []string{".ssh", ".gnupg", ".aws", ".config", ".local", "Library", "AppData"} {
		sensitive := filepath.Join(home, name)
		protected = append(protected, sensitive)
		if resolved, err := filepath.EvalSymlinks(sensitive); err == nil {
			protected = append(protected, resolved)
		}
	}
	for _, dir := range protected {
		// Shared home parents can contain ordinary workspace directories.
		shared := dir == "/Users" || dir == "/home" || strings.EqualFold(dir, filepath.Join(filepath.VolumeName(home)+string(os.PathSeparator), "Users"))
		if within(path, dir) || (!shared && within(dir, path)) {
			return errUnsafe
		}
	}
	return nil
}

func (b bridge) rootsFromDisk() (roots, error) {
	items := make(roots)
	data, err := os.ReadFile(b.config)
	if errors.Is(err, os.ErrNotExist) {
		return items, nil
	}
	if err != nil {
		return nil, err
	}
	if err := json.Unmarshal(data, &items); err != nil {
		return nil, err
	}
	if items == nil {
		return nil, errors.New("invalid roots configuration")
	}
	return items, nil
}

func (b bridge) updateRoots(change func(roots) error) error {
	dir := filepath.Dir(b.config)
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	lock, err := os.OpenFile(filepath.Join(dir, "roots.lock"), os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return err
	}
	defer lock.Close()
	if err := lockRoots(lock); err != nil {
		return err
	}
	items, err := b.rootsFromDisk()
	if err != nil {
		return err
	}
	if err := change(items); err != nil {
		return err
	}
	f, err := os.CreateTemp(dir, ".roots-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	err = json.NewEncoder(f).Encode(items)
	if err == nil {
		err = f.Sync()
	}
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	return os.Rename(f.Name(), b.config)
}

func (b bridge) info(root savedRoot) rootInfo {
	name := filepath.Base(root.Path)
	hint := "…/" + name
	if home, err := filepath.EvalSymlinks(b.home); err == nil && within(home, root.Path) {
		rel, _ := filepath.Rel(home, root.Path)
		hint = "~/" + filepath.ToSlash(rel)
	}
	return rootInfo{root.ID, name, hint}
}

func (b bridge) addRoot(project, path string) (rootInfo, error) {
	var info rootInfo
	abs, err := filepath.Abs(path)
	if err != nil {
		return info, err
	}
	path, err = filepath.EvalSymlinks(abs)
	if err != nil {
		return info, err
	}
	if err := b.checkRoot(path); err != nil {
		return info, err
	}
	stat, err := os.Stat(path)
	if err != nil || !stat.IsDir() {
		return info, errors.New("请选择目录")
	}
	err = b.updateRoots(func(items roots) error {
		for _, root := range items[project] {
			if within(root.Path, path) && within(path, root.Path) {
				info = b.info(root)
				return nil
			}
		}
		var id [16]byte
		if _, err := rand.Read(id[:]); err != nil {
			return err
		}
		root := savedRoot{hex.EncodeToString(id[:]), path}
		items[project] = append(items[project], root)
		info = b.info(root)
		return nil
	})
	return info, err
}

func (b bridge) removeRoot(project, id string) error {
	return b.updateRoots(func(items roots) error {
		for i, item := range items[project] {
			if item.ID == id {
				items[project] = append(items[project][:i], items[project][i+1:]...)
				if len(items[project]) == 0 {
					delete(items, project)
				}
				return nil
			}
		}
		return nil
	})
}

func (b bridge) resolve(root savedRoot, rel string) (string, string, error) {
	if strings.ContainsRune(rel, 0) || strings.HasPrefix(rel, "/") ||
		(runtime.GOOS == "windows" && strings.ContainsAny(rel, "\\:")) {
		return "", "", errUnsafe
	}
	for _, part := range strings.Split(rel, "/") {
		if part == ".." || ignoredEntry(part) {
			return "", "", errUnsafe
		}
	}
	base, err := filepath.EvalSymlinks(root.Path)
	if err != nil {
		return "", "", err
	}
	if base != root.Path {
		return "", "", errUnsafe
	}
	if err := b.checkRoot(base); err != nil {
		return "", "", err
	}
	target, err := filepath.EvalSymlinks(filepath.Join(base, filepath.FromSlash(rel)))
	if err != nil {
		return "", "", err
	}
	if !within(base, target) {
		return "", "", errUnsafe
	}
	resolvedRel, err := filepath.Rel(base, target)
	if err != nil {
		return "", "", err
	}
	for _, part := range strings.Split(filepath.ToSlash(resolvedRel), "/") {
		if ignoredEntry(part) {
			return "", "", errUnsafe
		}
	}
	if err := b.checkRoot(target); err != nil {
		return "", "", err
	}
	return base, target, nil
}

func rootFor(items roots, project, id string) (savedRoot, error) {
	for pid, list := range items {
		if project != "" && pid != project {
			continue
		}
		for _, root := range list {
			if root.ID == id {
				return root, nil
			}
		}
	}
	return savedRoot{}, fmt.Errorf("本地目录关联已失效")
}
