package main

import (
	"bytes"
	"encoding/json"
	"encoding/xml"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

type installation struct {
	binary       string
	launchAgent  string
	systemdUnit  string
	desktopEntry string
	runKey       string
	runValue     string
}

func installPaths(platform, home, appData string) installation {
	p := installation{binary: filepath.Join(home, ".local", "bin", "ibpc-local-bridge")}
	switch platform {
	case "windows":
		if appData == "" {
			appData = filepath.Join(home, "AppData", "Local")
		}
		dir := filepath.Join(appData, "iBPCBridge")
		p.binary = filepath.Join(dir, "ibpc-local-bridge.exe")
		p.runKey = `HKCU\Software\Microsoft\Windows\CurrentVersion\Run`
		p.runValue = "iBPCWorkspaceBridge"
	case "darwin":
		p.launchAgent = filepath.Join(home, "Library", "LaunchAgents", hostName+".plist")
	case "linux":
		p.systemdUnit = filepath.Join(home, ".config", "systemd", "user", "ibpc-local-bridge.service")
		p.desktopEntry = filepath.Join(home, ".config", "autostart", "ibpc-local-bridge.desktop")
	}
	return p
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

func (b bridge) stopRunningDaemon() {
	cfg, err := b.loadDaemon()
	if err == nil && len(cfg.Tokens) > 0 {
		_ = requestShutdown(defaultAddr, cfg.Tokens[len(cfg.Tokens)-1])
	}
	waitPortFree(defaultAddr, 2*time.Second)
	if runtime.GOOS == "windows" {
		client := &http.Client{Timeout: 500 * time.Millisecond}
		if resp, err := client.Get("http://" + defaultAddr + "/health"); err == nil {
			_ = resp.Body.Close()
			_ = exec.Command("taskkill", "/IM", filepath.Base(installPaths("windows", b.home, os.Getenv("LOCALAPPDATA")).binary), "/F").Run()
			waitPortFree(defaultAddr, 2*time.Second)
		}
	}
}

func (p installation) stopAutostart() {
	switch {
	case p.launchAgent != "":
		uid := currentUID()
		_ = exec.Command("launchctl", "bootout", fmt.Sprintf("gui/%s/%s", uid, hostName)).Run()
		_ = exec.Command("launchctl", "unload", "-w", p.launchAgent).Run()
	case p.systemdUnit != "":
		_ = exec.Command("systemctl", "--user", "disable", "--now", "ibpc-local-bridge.service").Run()
	}
}

func currentUID() string {
	if u, err := user.Current(); err == nil && u.Uid != "" {
		return u.Uid
	}
	return "501"
}

func (b bridge) cleanupLegacyExtension(home string, p installation) {
	legacyManifests := []string{
		filepath.Join(home, "Library", "Application Support", "Google", "Chrome", "NativeMessagingHosts", hostName+".json"),
		filepath.Join(home, "Library", "Application Support", "Microsoft Edge", "NativeMessagingHosts", hostName+".json"),
		filepath.Join(home, "Library", "Application Support", "Chromium", "NativeMessagingHosts", hostName+".json"),
		filepath.Join(home, ".config", "google-chrome", "NativeMessagingHosts", hostName+".json"),
		filepath.Join(home, ".config", "microsoft-edge", "NativeMessagingHosts", hostName+".json"),
		filepath.Join(home, ".config", "chromium", "NativeMessagingHosts", hostName+".json"),
	}
	if runtime.GOOS == "windows" {
		appData := os.Getenv("LOCALAPPDATA")
		if appData == "" {
			appData = filepath.Join(home, "AppData", "Local")
		}
		legacyManifests = append(legacyManifests, filepath.Join(appData, "iBPCBridge", hostName+".json"))
		_ = exec.Command("reg", "delete", `HKCU\Software\Google\Chrome\NativeMessagingHosts\`+hostName, "/f").Run()
	}
	for _, path := range legacyManifests {
		_ = os.Remove(path)
	}
	_ = os.RemoveAll(filepath.Join(home, ".local", "share", "ibpc-workbench", "extension"))
	if p.binary != "" {
		extBeside := filepath.Join(filepath.Dir(p.binary), "extension")
		_ = os.RemoveAll(extBeside)
	}
}

func (p installation) installBinary(source string) error {
	if source == p.binary {
		return nil
	}
	in, err := os.Open(source)
	if err != nil {
		return err
	}
	defer in.Close()
	return writeInstallFile(p.binary, 0755, func(w io.Writer) error {
		_, err := io.Copy(w, in)
		return err
	})
}

func (b bridge) persistInstallOptions(origin, token string) error {
	return b.updateDaemon(func(cfg *daemonConfig) error {
		if origin != "" {
			normalized, ok := normalizeOrigin(origin)
			if !ok {
				return errors.New("invalid --origin")
			}
			found := false
			for _, item := range cfg.Origins {
				if stored, ok := normalizeOrigin(item); ok && stored == normalized {
					found = true
					break
				}
			}
			if !found {
				cfg.Origins = append(cfg.Origins, normalized)
			}
		}
		if token != "" {
			if !validTokenPattern.MatchString(token) {
				return errors.New("invalid --token")
			}
			cfg.Tokens = appendToken(cfg.Tokens, token)
		}
		return nil
	})
}

func xmlText(s string) string {
	var buf bytes.Buffer
	_ = xml.EscapeText(&buf, []byte(s))
	return buf.String()
}

func (p installation) writeLaunchAgent() error {
	plist := fmt.Sprintf(`<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
  <key>Label</key>
  <string>%s</string>
  <key>ProgramArguments</key>
  <array>
    <string>%s</string>
    <string>serve</string>
  </array>
  <key>RunAtLoad</key>
  <true/>
  <key>KeepAlive</key>
  <true/>
  <key>LimitLoadToSessionType</key>
  <string>Aqua</string>
</dict>
</plist>
`, xmlText(hostName), xmlText(p.binary))
	return writeInstallFile(p.launchAgent, 0644, func(w io.Writer) error {
		_, err := io.WriteString(w, plist)
		return err
	})
}

func (p installation) writeLinuxAutostart() error {
	unit := fmt.Sprintf(`[Unit]
Description=iBPC Local Workspace Bridge
After=default.target

[Service]
ExecStart=%s serve
Restart=on-failure

[Install]
WantedBy=default.target
`, p.binary)
	if err := writeInstallFile(p.systemdUnit, 0644, func(w io.Writer) error {
		_, err := io.WriteString(w, unit)
		return err
	}); err != nil {
		return err
	}
	desktop := fmt.Sprintf(`[Desktop Entry]
Type=Application
Name=iBPC Local Workspace Bridge
Exec=%s serve
X-GNOME-Autostart-enabled=true
NoDisplay=true
`, p.binary)
	return writeInstallFile(p.desktopEntry, 0644, func(w io.Writer) error {
		_, err := io.WriteString(w, desktop)
		return err
	})
}

func (p installation) startDaemon() error {
	switch {
	case p.launchAgent != "":
		if err := p.writeLaunchAgent(); err != nil {
			return err
		}
		uid := currentUID()
		domain := "gui/" + uid
		_ = exec.Command("launchctl", "bootout", domain+"/"+hostName).Run()
		if err := exec.Command("launchctl", "bootstrap", domain, p.launchAgent).Run(); err != nil {
			if err := exec.Command("launchctl", "load", "-w", p.launchAgent).Run(); err != nil {
				return err
			}
		}
	case p.runKey != "":
		command := fmt.Sprintf(`"%s" serve`, p.binary)
		if err := exec.Command("reg", "add", p.runKey, "/v", p.runValue, "/t", "REG_SZ", "/d", command, "/f").Run(); err != nil {
			return err
		}
		cmd := exec.Command("powershell.exe", "-NoProfile", "-NonInteractive", "-Command",
			`Start-Process -FilePath $env:IBPC_BRIDGE_BIN -ArgumentList 'serve' -WindowStyle Hidden`)
		cmd.Env = append(os.Environ(), "IBPC_BRIDGE_BIN="+p.binary)
		if err := cmd.Start(); err != nil {
			return err
		}
		_ = cmd.Process.Release()
	case p.systemdUnit != "":
		if err := p.writeLinuxAutostart(); err != nil {
			return err
		}
		if err := exec.Command("systemctl", "--user", "daemon-reload").Run(); err == nil {
			if err := exec.Command("systemctl", "--user", "enable", "--now", "ibpc-local-bridge.service").Run(); err == nil {
				return waitHealth(defaultAddr, 8*time.Second)
			}
		}
		cmd := exec.Command(p.binary, "serve")
		if err := cmd.Start(); err != nil {
			return err
		}
		_ = cmd.Process.Release()
	default:
		cmd := exec.Command(p.binary, "serve")
		if err := cmd.Start(); err != nil {
			return err
		}
		_ = cmd.Process.Release()
	}
	return waitHealth(defaultAddr, 8*time.Second)
}

func (p installation) install(b bridge, source, origin, token string, start bool) error {
	if origin != "" {
		if _, ok := normalizeOrigin(origin); !ok {
			return errors.New("invalid --origin")
		}
	}
	if token != "" && !validTokenPattern.MatchString(token) {
		return errors.New("invalid --token")
	}
	p.stopAutostart()
	b.stopRunningDaemon()
	if err := p.installBinary(source); err != nil {
		return err
	}
	b.cleanupLegacyExtension(b.home, p)
	if origin != "" || token != "" {
		if err := b.persistInstallOptions(origin, token); err != nil {
			return err
		}
	}
	if runtime.GOOS == "darwin" {
		_ = exec.Command("xattr", "-dr", "com.apple.quarantine", p.binary).Run()
	}
	if !start {
		return nil
	}
	return p.startDaemon()
}

func (p installation) uninstall(b bridge, executable string) error {
	var result error
	p.stopAutostart()
	b.stopRunningDaemon()
	if p.launchAgent != "" {
		if err := os.Remove(p.launchAgent); err != nil && !errors.Is(err, os.ErrNotExist) {
			result = errors.Join(result, err)
		}
	}
	if p.systemdUnit != "" {
		if err := os.Remove(p.systemdUnit); err != nil && !errors.Is(err, os.ErrNotExist) {
			result = errors.Join(result, err)
		}
	}
	if p.desktopEntry != "" {
		if err := os.Remove(p.desktopEntry); err != nil && !errors.Is(err, os.ErrNotExist) {
			result = errors.Join(result, err)
		}
	}
	if p.runKey != "" {
		_ = exec.Command("reg", "delete", p.runKey, "/v", p.runValue, "/f").Run()
	}
	b.cleanupLegacyExtension(b.home, p)
	if err := os.Remove(b.daemonPath()); err != nil && !errors.Is(err, os.ErrNotExist) {
		result = errors.Join(result, err)
	}
	_ = os.Remove(filepath.Join(filepath.Dir(b.daemonPath()), "daemon.lock"))
	if p.runKey != "" && within(executable, p.binary) && within(p.binary, executable) {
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
		origin := flags.String("origin", "", "allowed browser origin")
		token := flags.String("token", "", "pre-shared pairing token")
		noStart := flags.Bool("no-start", false, "install without starting daemon")
		_ = flags.String("ext-id", "", "ignored (legacy Chrome extension id)")
		if err := flags.Parse(args); err != nil {
			return err
		}
		if flags.NArg() > 0 {
			return errors.New("usage: ibpc-local-bridge install [--origin URL] [--token HEX] [--no-start]")
		}
		if err := p.install(b, executable, *origin, *token, !*noStart); err != nil {
			return err
		}
		fmt.Println(p.binary)
		return nil
	case "uninstall":
		return p.uninstall(b, executable)
	case "doctor":
		return b.doctor(p)
	default:
		return errors.New("usage: ibpc-local-bridge [serve|install|uninstall|doctor]")
	}
}

func (b bridge) doctor(p installation) error {
	binary, err := os.Stat(p.binary)
	hasBinary := err == nil && binary.Mode().IsRegular() && (p.runKey != "" || binary.Mode().Perm()&0100 != 0)
	autostartOK := false
	switch {
	case p.launchAgent != "":
		data, err := os.ReadFile(p.launchAgent)
		autostartOK = err == nil && strings.Contains(string(data), p.binary) && strings.Contains(string(data), "serve")
	case p.systemdUnit != "":
		data, err := os.ReadFile(p.systemdUnit)
		autostartOK = err == nil && strings.Contains(string(data), p.binary)
	case p.runKey != "":
		out, err := exec.Command("reg", "query", p.runKey, "/v", p.runValue).Output()
		autostartOK = err == nil && strings.Contains(string(out), p.binary)
	default:
		autostartOK = true
	}
	configOK := b.checkConfig()
	daemonOK := false
	docClient := &http.Client{Timeout: 2 * time.Second}
	if resp, err := docClient.Get("http://" + defaultAddr + "/health"); err == nil {
		_ = resp.Body.Close()
		daemonOK = resp.StatusCode == http.StatusOK
	}
	ok := hasBinary && autostartOK && configOK && daemonOK
	return json.NewEncoder(os.Stdout).Encode(response{
		"ok": ok, "binary": p.binary, "binary_ready": hasBinary,
		"autostart_ready": autostartOK, "config": b.config, "config_ready": configOK,
		"daemon_ready": daemonOK, "addr": defaultAddr,
	})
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
