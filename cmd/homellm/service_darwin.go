package main

import (
	"bytes"
	"encoding/xml"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

// launchdService is a per-user launchd agent: it starts when the user logs in and launchd
// restarts it if it exits. An agent (not a system daemon) because Ollama, ComfyUI and the GPU
// belong to the logged-in user's session on a Mac.
type launchdService struct{}

func newService() service { return launchdService{} }

const launchdLabel = "com.homellm.server"

func (launchdService) plistPath() string {
	home, _ := os.UserHomeDir()
	return filepath.Join(home, "Library", "LaunchAgents", launchdLabel+".plist")
}

func (launchdService) domain() string { return fmt.Sprintf("gui/%d", os.Getuid()) }

func (s launchdService) install(exe string, args []string, logPath string) error {
	esc := func(v string) string {
		var b bytes.Buffer
		xml.EscapeText(&b, []byte(v))
		return b.String()
	}
	var argv strings.Builder
	for _, a := range append([]string{exe}, args...) {
		argv.WriteString("    <string>" + esc(a) + "</string>\n")
	}
	plist := `<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
  <key>Label</key><string>` + launchdLabel + `</string>
  <key>ProgramArguments</key>
  <array>
` + argv.String() + `  </array>
  <key>RunAtLoad</key><true/>
  <key>KeepAlive</key><true/>
  <key>ThrottleInterval</key><integer>5</integer>
  <key>ProcessType</key><string>Interactive</string>
  <key>StandardOutPath</key><string>` + esc(logPath) + `</string>
  <key>StandardErrorPath</key><string>` + esc(logPath) + `</string>
</dict>
</plist>
`
	if err := os.MkdirAll(filepath.Dir(s.plistPath()), 0o755); err != nil {
		return err
	}
	s.uninstallQuiet()
	if err := os.WriteFile(s.plistPath(), []byte(plist), 0o644); err != nil {
		return err
	}
	return run("launchctl", "bootstrap", s.domain(), s.plistPath())
}

func (s launchdService) uninstallQuiet() {
	exec.Command("launchctl", "bootout", s.domain()+"/"+launchdLabel).Run()
}

func (s launchdService) uninstall() error {
	s.uninstallQuiet()
	err := os.Remove(s.plistPath())
	if os.IsNotExist(err) {
		return nil
	}
	return err
}

func (s launchdService) start() error {
	if exec.Command("launchctl", "print", s.domain()+"/"+launchdLabel).Run() != nil {
		return run("launchctl", "bootstrap", s.domain(), s.plistPath())
	}
	return run("launchctl", "kickstart", s.domain()+"/"+launchdLabel)
}

func (s launchdService) stop() error {
	if err := run("launchctl", "bootout", s.domain()+"/"+launchdLabel); err != nil {
		return err
	}
	// bootout returns before the job is gone; a start (restart) right away would find it
	// still there, kickstart it and lose it.
	for i := 0; i < 50 && exec.Command("launchctl", "print", s.domain()+"/"+launchdLabel).Run() == nil; i++ {
		time.Sleep(200 * time.Millisecond)
	}
	return nil
}

func (s launchdService) status() (string, error) {
	out, err := exec.Command("launchctl", "print", s.domain()+"/"+launchdLabel).CombinedOutput()
	if err != nil {
		if _, statErr := os.Stat(s.plistPath()); statErr != nil {
			return "not installed", nil
		}
		return "installed, not loaded (homellm service start)", nil
	}
	for _, line := range strings.Split(string(out), "\n") {
		if t := strings.TrimSpace(line); strings.HasPrefix(t, "state = ") {
			return strings.TrimPrefix(t, "state = "), nil
		}
	}
	return "loaded", nil
}

func run(name string, args ...string) error {
	out, err := exec.Command(name, args...).CombinedOutput()
	if err != nil {
		return fmt.Errorf("%s %s: %v: %s", name, strings.Join(args, " "), err, strings.TrimSpace(string(out)))
	}
	return nil
}
