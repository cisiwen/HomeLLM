package home

import (
	"context"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"time"
)

// KeepOllamaRunning starts `ollama serve` whenever the local Ollama at baseURL isn't answering,
// and restarts it if it exits, until ctx ends. Ollama usually starts with its own app at login,
// but HomeLLM runs as a service from boot, before anyone logs in (on a headless box, nobody
// ever does) - which once left a PC with HomeLLM up and chat down. If Ollama is already
// running (its app, or its own Linux service), this does nothing. Only for an Ollama on this
// machine: a remote LLM server is someone else's to run.
func KeepOllamaRunning(ctx context.Context, baseURL string) {
	u, err := url.Parse(baseURL)
	if err != nil || !isLoopback(u.Hostname()) {
		return
	}
	for ctx.Err() == nil {
		if !ollamaUp(baseURL) {
			if bin := findOllama(); bin == "" {
				slog.Warn("Ollama isn't running and isn't installed; chat won't work until it is", "url", baseURL)
			} else {
				runOllama(ctx, bin, u.Host) // returns when it exits
				continue
			}
		}
		select {
		case <-ctx.Done():
		case <-time.After(30 * time.Second):
		}
	}
}

func runOllama(ctx context.Context, bin, hostPort string) {
	cmd := exec.CommandContext(ctx, bin, "serve")
	cmd.Env = append(os.Environ(), "OLLAMA_HOST="+hostPort)
	slog.Info("starting Ollama", "bin", bin, "host", hostPort)
	start := time.Now()
	if err := cmd.Run(); err != nil && ctx.Err() == nil {
		slog.Warn("Ollama exited", "err", err)
	}
	if time.Since(start) < 10*time.Second {
		// Crashing at once (or someone else took the port): don't spin.
		select {
		case <-ctx.Done():
		case <-time.After(30 * time.Second):
		}
	}
}

func ollamaUp(baseURL string) bool {
	c := http.Client{Timeout: 2 * time.Second}
	resp, err := c.Get(baseURL + "/api/version")
	if err != nil {
		return false
	}
	resp.Body.Close()
	return resp.StatusCode == http.StatusOK
}

func isLoopback(host string) bool {
	if host == "localhost" {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

// findOllama looks for the ollama binary on PATH and where its installers put it.
func findOllama() string {
	if p, err := exec.LookPath("ollama"); err == nil {
		return p
	}
	var candidates []string
	switch runtime.GOOS {
	case "darwin":
		candidates = []string{"/Applications/Ollama.app/Contents/Resources/ollama", "/usr/local/bin/ollama", "/opt/homebrew/bin/ollama"}
	case "windows":
		candidates = []string{filepath.Join(os.Getenv("LOCALAPPDATA"), "Programs", "Ollama", "ollama.exe")}
	default:
		candidates = []string{"/usr/local/bin/ollama", "/usr/bin/ollama"}
	}
	for _, c := range candidates {
		if fi, err := os.Stat(c); err == nil && !fi.IsDir() {
			return c
		}
	}
	return ""
}
