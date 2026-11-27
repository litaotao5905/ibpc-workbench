package main

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"runtime"
	"strings"
)

func pickFolder(ctx context.Context) (string, error) {
	var command *exec.Cmd
	switch runtime.GOOS {
	case "darwin":
		command = exec.CommandContext(ctx, "osascript", "-e", `POSIX path of (choose folder with prompt "选择 iBPC 本地工作区目录")`)
	case "windows":
		command = exec.CommandContext(ctx, "powershell.exe", "-NoProfile", "-STA", "-Command", `
$ErrorActionPreference = 'Stop'
[Console]::OutputEncoding = [System.Text.UTF8Encoding]::new($false)
Add-Type -AssemblyName System.Windows.Forms
$owner = New-Object System.Windows.Forms.Form
$owner.TopMost = $true
$owner.ShowInTaskbar = $false
$dialog = New-Object System.Windows.Forms.FolderBrowserDialog
$dialog.Description = 'iBPC - Select a local workspace folder'
try {
  if ($dialog.ShowDialog($owner) -eq [System.Windows.Forms.DialogResult]::OK) {
    [Console]::WriteLine($dialog.SelectedPath)
  }
} finally {
  $dialog.Dispose()
  $owner.Dispose()
}
`)
	case "linux":
		return pickLinuxFolder(ctx)
	}
	if command == nil {
		return "", errors.New("原生目录选择器不可用，Linux 请安装 zenity 或 kdialog")
	}
	data, err := command.Output()
	if err != nil {
		var exit *exec.ExitError
		if errors.As(err, &exit) && runtime.GOOS == "darwin" && strings.Contains(string(exit.Stderr), "(-128)") {
			return "", nil
		}
		return "", errors.New("无法打开系统目录选择器")
	}
	path := strings.TrimSuffix(string(data), "\n")
	if runtime.GOOS == "windows" {
		path = strings.TrimSuffix(path, "\r")
	}
	return path, nil
}

func pickLinuxFolder(ctx context.Context) (string, error) {
	options := [][]string{
		{"zenity", "--file-selection", "--directory", "--title=选择 iBPC 本地工作区目录"},
		{"kdialog", "--getexistingdirectory", ".", "--title", "选择 iBPC 本地工作区目录"},
	}
	available := false
	for _, args := range options {
		path, err := exec.LookPath(args[0])
		if err != nil {
			continue
		}
		available = true
		result, err := exec.CommandContext(ctx, path, args[1:]...).Output()
		if err == nil {
			return strings.TrimSuffix(string(result), "\n"), nil
		}
		var exit *exec.ExitError
		if errors.As(err, &exit) && exit.ExitCode() == 1 {
			stderr := strings.ToLower(string(exit.Stderr))
			if len(stderr) == 0 || ((os.Getenv("DISPLAY") != "" || os.Getenv("WAYLAND_DISPLAY") != "") &&
				!strings.Contains(stderr, "display") && !strings.Contains(stderr, "could not connect")) {
				return "", nil
			}
		}
	}
	if available {
		return "", errors.New("无法打开系统目录选择器")
	}
	return "", errors.New("原生目录选择器不可用，Linux 请安装 zenity 或 kdialog")
}
