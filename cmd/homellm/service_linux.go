package main

import (
	"fmt"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"strings"
)

// systemdService is a systemd user unit: restarted if it exits, and started at boot once
// "lingering" is on for the user (otherwise at login). A user unit (not a system one) so it
// needs no root and runs with the same home folder, Ollama models and GPU access as the user.
type systemdService struct{}

func newService() service { return systemdService{} }

func (systemdService) unitPath() string {
	dir, err := os.UserConfigDir()
	if err != nil {
		home, _ := os.UserHomeDir()
		dir = filepath.Join(home, ".config")
	}
	return filepath.Join(dir, "systemd", "user", serviceName+".service")
}

// systemdQuote quotes one ExecStart word.
func systemdQuote(s string) string {
	return `"` + strings.NewReplacer(`\`, `\\`, `"`, `\"`, "%", "%%", "$", "$$").Replace(s) + `"`
}

func (s systemdService) install(exe string, args []string, logPath string) error {
	words := []string{systemdQuote(exe)}
	for _, a := range args {
		words = append(words, systemdQuote(a))
	}
	unit := `[Unit]
Description=HomeLLM home server
After=network-online.target
Wants=network-online.target

[Service]
ExecStart=` + strings.Join(words, " ") + `
Restart=always
RestartSec=5

[Install]
WantedBy=default.target
`
	if err := os.MkdirAll(filepath.Dir(s.unitPath()), 0o755); err != nil {
		return err
	}
	if err := os.WriteFile(s.unitPath(), []byte(unit), 0o644); err != nil {
		return err
	}
	if err := run("systemctl", "--user", "daemon-reload"); err != nil {
		return err
	}
	if err := run("systemctl", "--user", "enable", "--now", serviceName); err != nil {
		return err
	}
	// Start at boot rather than at login. Many systems let users do this for themselves; if
	// not, say how.
	if u, err := user.Current(); err == nil {
		if exec.Command("loginctl", "enable-linger", u.Username).Run() != nil {
			fmt.Printf("Note: to start HomeLLM at boot without logging in, run: sudo loginctl enable-linger %s\n", u.Username)
		}
	}
	return nil
}

func (s systemdService) uninstall() error {
	exec.Command("systemctl", "--user", "disable", "--now", serviceName).Run()
	err := os.Remove(s.unitPath())
	if err != nil && !os.IsNotExist(err) {
		return err
	}
	return run("systemctl", "--user", "daemon-reload")
}

func (systemdService) start() error { return run("systemctl", "--user", "start", serviceName) }
func (systemdService) stop() error  { return run("systemctl", "--user", "stop", serviceName) }

func (s systemdService) status() (string, error) {
	if _, err := os.Stat(s.unitPath()); err != nil {
		return "not installed", nil
	}
	out, _ := exec.Command("systemctl", "--user", "is-active", serviceName).Output()
	return strings.TrimSpace(string(out)), nil
}

func run(name string, args ...string) error {
	out, err := exec.Command(name, args...).CombinedOutput()
	if err != nil {
		return fmt.Errorf("%s %s: %v: %s", name, strings.Join(args, " "), err, strings.TrimSpace(string(out)))
	}
	return nil
}
