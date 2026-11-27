package main

import (
	"context"
	"encoding/base64"
	"errors"
	"io"
	"mime"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"time"
	"unicode/utf8"
)

const maxChunk = 512 * 1024
const maxFile = 20 * 1024 * 1024

var launchLocalFile = defaultOpenLocalFile

type entry struct {
	Name     string    `json:"name"`
	Kind     string    `json:"kind"`
	Size     int64     `json:"size"`
	Modified time.Time `json:"mtime"`
	Ext      string    `json:"ext"`
}

func ignoredEntry(name string) bool {
	switch strings.ToLower(name) {
	case ".git", "node_modules", ".ds_store":
		return true
	}
	return false
}

func (b bridge) openTarget(root savedRoot, path string, dir bool) (*os.File, os.FileInfo, error) {
	_, target, err := b.resolve(root, path)
	if err != nil {
		return nil, nil, err
	}
	info, err := os.Stat(target)
	if err != nil {
		return nil, nil, err
	}
	if (dir && !info.IsDir()) || (!dir && !info.Mode().IsRegular()) {
		return nil, nil, errors.New("文件类型不受支持")
	}
	f, err := openLocalFile(target)
	if err != nil {
		return nil, nil, err
	}
	actual, err := f.Stat()
	_, current, resolveErr := b.resolve(root, path)
	verified, statErr := os.Stat(current)
	if err != nil || resolveErr != nil || statErr != nil || current != target ||
		!os.SameFile(info, actual) || !os.SameFile(verified, actual) {
		f.Close()
		return nil, nil, errUnsafe
	}
	return f, actual, nil
}

func (b bridge) listDir(root savedRoot, path string) ([]entry, error) {
	f, _, err := b.openTarget(root, path, true)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	children, err := f.ReadDir(-1)
	if err != nil {
		return nil, err
	}
	items := make([]entry, 0, len(children))
	for _, child := range children {
		if ignoredEntry(child.Name()) || !utf8.ValidString(child.Name()) || child.Type()&os.ModeSymlink != 0 {
			continue
		}
		info, err := child.Info()
		if err != nil {
			continue
		}
		kind := "file"
		ext := strings.ToLower(filepath.Ext(child.Name()))
		if info.IsDir() {
			kind, ext = "folder", ""
		} else if !info.Mode().IsRegular() {
			continue
		}
		items = append(items, entry{child.Name(), kind, info.Size(), info.ModTime(), ext})
	}
	sort.Slice(items, func(i, j int) bool {
		a, b := items[i], items[j]
		if a.Kind != b.Kind {
			return a.Kind == "folder"
		}
		return a.Name < b.Name
	})
	return items, nil
}

func (b bridge) readFile(root savedRoot, req request) (response, error) {
	if req.Offset < 0 || req.Limit < 0 {
		return nil, errors.New("无效的读取范围")
	}
	limit := req.Limit
	if limit == 0 || limit > maxChunk {
		limit = maxChunk
	}
	f, stat, err := b.openTarget(root, req.Path, false)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	size := stat.Size()
	if size > maxFile {
		return failure("FILE_TOO_LARGE", "文件超过 20 MB"), nil
	}
	if req.Offset > size {
		return nil, errors.New("读取偏移超出文件范围")
	}
	chunk := make([]byte, min(int64(limit), size-req.Offset))
	n, err := f.ReadAt(chunk, req.Offset)
	if err != nil {
		if errors.Is(err, io.EOF) {
			return nil, errors.New("文件在读取期间发生变化，请重试")
		}
		return nil, err
	}
	name := filepath.Base(req.Path)
	kind := mime.TypeByExtension(strings.ToLower(filepath.Ext(name)))
	if kind == "" {
		kind = "application/octet-stream"
	}
	return response{"ok": true, "name": name, "mime": kind, "size": size, "mtime": stat.ModTime(),
		"chunk_b64": base64.StdEncoding.EncodeToString(chunk[:n]), "eof": req.Offset+int64(n) == size}, nil
}

func (b bridge) openFile(root savedRoot, path string) (response, error) {
	f, _, err := b.openTarget(root, path, false)
	if err != nil {
		return nil, err
	}
	target := f.Name()
	f.Close()
	if err := launchLocalFile(target); err != nil {
		return nil, err
	}
	return response{"ok": true}, nil
}

func defaultOpenLocalFile(target string) error {
	switch runtime.GOOS {
	case "darwin":
		return exec.Command("open", target).Run()
	case "windows":
		return exec.Command("powershell.exe", "-NoProfile", "-NonInteractive", "-Command",
			"Start-Process -LiteralPath $args[0]", target).Run()
	case "linux":
		xdgPath, err := exec.LookPath("xdg-open")
		if err != nil {
			return errors.New("未找到 xdg-open，请安装 xdg-utils 后重试")
		}
		cmd := exec.Command(xdgPath, target)
		if err := cmd.Start(); err != nil {
			return err
		}
		go func() { _ = cmd.Wait() }()
		return nil
	default:
		return errors.New("当前系统不支持用默认应用打开文件")
	}
}

func failure(code, message string) response {
	return response{"ok": false, "code": code, "message": message}
}

func (b bridge) handle(req request) response {
	return b.handleContext(context.Background(), req)
}

func (b bridge) handleContext(ctx context.Context, req request) response {
	reply, err := b.dispatch(ctx, req)
	if errors.Is(err, errUnsafe) {
		return failure("UNSAFE_PATH", err.Error())
	}
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return failure("NOT_FOUND", "本地文件或目录不存在")
		}
		if errors.Is(err, os.ErrPermission) {
			return failure("ACCESS_DENIED", "无法访问本地文件或目录")
		}
		var pathError *os.PathError
		var linkError *os.LinkError
		if errors.As(err, &pathError) || errors.As(err, &linkError) {
			return failure("LOCAL_IO_ERROR", "本地文件操作失败")
		}
		return failure("BRIDGE_ERROR", err.Error())
	}
	return reply
}

func (b bridge) dispatch(ctx context.Context, req request) (response, error) {
	switch req.Op {
	case "ping":
		return response{"ok": true, "version": version, "os": runtime.GOOS, "arch": runtime.GOARCH}, nil
	case "list_roots", "pick_root", "remove_root", "list_dir", "read_file", "open_file":
	default:
		return failure("UNKNOWN_OPERATION", "未知本地工作区操作"), nil
	}
	if len(req.Project) > 256 || (req.Project == "" && req.Op != "list_dir" && req.Op != "read_file" && req.Op != "open_file") {
		return failure("INVALID_PROJECT", "请选择项目"), nil
	}
	switch req.Op {
	case "pick_root":
		path, err := pickFolder(ctx)
		if err != nil {
			return nil, err
		}
		if path == "" {
			return response{"ok": true, "cancelled": true}, nil
		}
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		root, err := b.addRoot(req.Project, path)
		return response{"ok": true, "root": root}, err
	case "remove_root":
		return response{"ok": true}, b.removeRoot(req.Project, req.Root)
	}
	items, err := b.rootsFromDisk()
	if err != nil {
		return nil, err
	}
	if req.Op == "list_roots" {
		list := make([]rootInfo, 0, len(items[req.Project]))
		for _, root := range items[req.Project] {
			list = append(list, b.info(root))
		}
		return response{"ok": true, "roots": list}, nil
	}
	root, err := rootFor(items, req.Project, req.Root)
	if err != nil {
		return nil, err
	}
	if req.Op == "list_dir" {
		children, err := b.listDir(root, req.Path)
		return response{"ok": true, "entries": children}, err
	}
	if req.Op == "open_file" {
		return b.openFile(root, req.Path)
	}
	return b.readFile(root, req)
}
