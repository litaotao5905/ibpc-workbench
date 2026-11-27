package main

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"

	"ibpc-workbench/internal/bridgeidentity"
)

type installation struct {
	binary    string
	manifests []string
	registry  string
}

type manifest struct {
	Name        string   `json:"name"`
	Description string   `json:"description"`
	Path        string   `json:"path"`
	Type        string   `json:"type"`
	Origins     []string `json:"allowed_origins"`
}

const extensionID = bridgeidentity.ExtensionID

var validExtensionID = regexp.MustCompile(`^[a-p]{32}$`)

func installPaths(platform, home, appData string) installation {
	p := installation{binary: filepath.Join(home, ".local", "bin", "ibpc-local-bridge")}
	var dirs []string
	switch platform {
	case "windows":
		if appData == "" {
			appData = filepath.Join(home, "AppData", "Local")
		}
		dir := filepath.Join(appData, "iBPCBridge")
		p.binary = filepath.Join(dir, "ibpc-local-bridge.exe")
		dirs = []string{dir}
		p.registry = `HKCU\Software\Google\Chrome\NativeMessagingHosts\` + hostName
	case "darwin":
		base := filepath.Join(home, "Library", "Application Support")
		dirs = []string{filepath.Join(base, "Google", "Chrome")}
		dirs = append(dirs, existingDirs(base, "Microsoft Edge", "Chromium")...)
	case "linux":
		base := filepath.Join(home, ".config")
		dirs = []string{filepath.Join(base, "google-chrome")}
		dirs = append(dirs, existingDirs(base, "microsoft-edge", "chromium")...)
	}
	for _, dir := range dirs {
		if platform != "windows" {
			dir = filepath.Join(dir, "NativeMessagingHosts")
		}
		p.manifests = append(p.manifests, filepath.Join(dir, hostName+".json"))
	}
	return p
}

func existingDirs(base string, names ...string) []string {
	var dirs []string
	for _, name := range names {
		dir := filepath.Join(base, name)
		if info, err := os.Stat(dir); err == nil && info.IsDir() {
			dirs = append(dirs, dir)
		}
	}
	return dirs
}

func writeInstallFile(path string, mode os.FileMode, write func(io.Writer) error) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	f, err := os.CreateTemp(dir, ".bridge-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	err = f.Chmod(mode)
	if err == nil {
		err = write(f)
	}
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	return os.Rename(f.Name(), path)
}

func (p installation) install(source, id string) error {
	if !validExtensionID.MatchString(id) {
		return errors.New("invalid Chrome extension ID")
	}
	if source != p.binary {
		in, err := os.Open(source)
		if err != nil {
			return err
		}
		defer in.Close()
		if err := writeInstallFile(p.binary, 0755, func(w io.Writer) error {
			_, err := io.Copy(w, in)
			return err
		}); err != nil {
			return err
		}
	}
	spec := manifest{hostName, "iBPC Workbench Local Workspace Bridge", p.binary, "stdio",
		[]string{"chrome-extension://" + id + "/"}}
	for _, path := range p.manifests {
		if err := writeInstallFile(path, 0600, func(w io.Writer) error {
			return json.NewEncoder(w).Encode(spec)
		}); err != nil {
			return err
		}
	}
	if p.registry != "" {
		return exec.Command("reg", "add", p.registry, "/ve", "/t", "REG_SZ", "/d", p.manifests[0], "/f").Run()
	}
	return nil
}

func (p installation) uninstall(executable string) error {
	var result error
	if p.registry != "" {
		if exec.Command("reg", "query", p.registry, "/ve").Run() == nil {
			result = exec.Command("reg", "delete", p.registry, "/f").Run()
		}
	}
	for _, path := range p.manifests {
		if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
			result = errors.Join(result, err)
		}
	}
	if p.registry != "" && within(executable, p.binary) && within(p.binary, executable) {
		command := exec.Command("powershell.exe", "-NoProfile", "-NonInteractive", "-Command",
			`Wait-Process -Id $env:IBPC_UNINSTALL_PID -ErrorAction SilentlyContinue; Remove-Item -LiteralPath $env:IBPC_UNINSTALL_BINARY -Force`)
		command.Env = append(os.Environ(), fmt.Sprintf("IBPC_UNINSTALL_PID=%d", os.Getpid()), "IBPC_UNINSTALL_BINARY="+p.binary)
		if err := command.Start(); err != nil {
			return errors.Join(result, err)
		}
		return errors.Join(result, command.Process.Release())
	}
	if err := os.Remove(p.binary); err != nil && !errors.Is(err, os.ErrNotExist) {
		result = errors.Join(result, err)
	}
	return result
}

func (b bridge) cli(op string, args []string) error {
	p := installPaths(runtime.GOOS, b.home, os.Getenv("LOCALAPPDATA"))
	executable, err := os.Executable()
	if err != nil {
		return err
	}
	switch op {
	case "install":
		flags := flag.NewFlagSet(op, flag.ContinueOnError)
		id := flags.String("ext-id", extensionID, "Chrome extension ID")
		if err := flags.Parse(args); err != nil {
			return err
		}
		if flags.NArg() > 0 {
			return errors.New("usage: ibpc-local-bridge install [--ext-id ID]")
		}
		if err := p.install(executable, *id); err != nil {
			return err
		}
		fmt.Println(p.binary)
		return nil
	case "uninstall":
		return p.uninstall(executable)
	case "doctor":
		return b.doctor(p)
	default:
		return errors.New("usage: ibpc-local-bridge [install|uninstall|doctor]")
	}
}

func (b bridge) doctor(p installation) error {
	binary, err := os.Stat(p.binary)
	hasBinary := err == nil && binary.Mode().IsRegular() && (p.registry != "" || binary.Mode().Perm()&0100 != 0)
	manifests := make(map[string]bool, len(p.manifests))
	ok := hasBinary && len(p.manifests) > 0
	for _, path := range p.manifests {
		data, err := os.ReadFile(path)
		var spec manifest
		present := err == nil && json.Unmarshal(data, &spec) == nil && spec.Name == hostName &&
			spec.Path == p.binary && spec.Type == "stdio" && len(spec.Origins) == 1 &&
			validOrigin(spec.Origins[0])
		manifests[path] = present
		ok = ok && present
	}
	registryOK := p.registry == "" || exec.Command("reg", "query", p.registry, "/ve").Run() == nil
	configOK := b.checkConfig()
	return json.NewEncoder(os.Stdout).Encode(response{"ok": ok && registryOK && configOK, "binary": p.binary,
		"binary_ready": hasBinary, "manifests": manifests, "registry_ready": registryOK, "config": b.config, "config_ready": configOK})
}

func validOrigin(origin string) bool {
	id, found := strings.CutPrefix(origin, "chrome-extension://")
	return found && strings.HasSuffix(id, "/") && validExtensionID.MatchString(strings.TrimSuffix(id, "/"))
}

func (b bridge) checkConfig() bool {
	if _, err := b.rootsFromDisk(); err != nil {
		return false
	}
	dir := filepath.Dir(b.config)
	if err := os.MkdirAll(dir, 0700); err != nil {
		return false
	}
	file, err := os.CreateTemp(dir, ".doctor-*")
	if err != nil {
		return false
	}
	return errors.Join(file.Close(), os.Remove(file.Name())) == nil
}
