package home

import (
	"context"
	"io"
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

// Helper is a program HomeLLM depends on (Ollama, ComfyUI, Studio) that it can start itself.
type Helper struct {
	Name string
	// Up reports whether it's already answering (started by someone else, or by us).
	Up func() bool
	// Command builds the command that runs it in the foreground; nil when it can't be found.
	Command func(ctx context.Context) *exec.Cmd
	// Log receives its output (nil: discarded).
	Log io.Writer
}

// KeepRunning starts h whenever it isn't answering, and restarts it if it exits, until ctx
// ends. If it's already running (its own app, its own service), this leaves it alone.
func KeepRunning(ctx context.Context, h Helper) {
	warned := false
	for ctx.Err() == nil {
		if !h.Up() {
			if cmd := h.Command(ctx); cmd == nil {
				if !warned {
					slog.Warn(h.Name+" isn't running and can't be found", "name", h.Name)
					warned = true
				}
			} else {
				runHelper(ctx, h, cmd) // returns when it exits
				continue
			}
		}
		wait(ctx, 30*time.Second)
	}
}

func runHelper(ctx context.Context, h Helper, cmd *exec.Cmd) {
	if h.Log != nil {
		cmd.Stdout, cmd.Stderr = h.Log, h.Log
	}
	slog.Info("starting "+h.Name, "cmd", cmd.Path)
	start := time.Now()
	if err := cmd.Run(); err != nil && ctx.Err() == nil {
		slog.Warn(h.Name+" exited", "err", err)
	}
	if time.Since(start) < 10*time.Second {
		// Crashing at once (or someone else took the port): don't spin.
		wait(ctx, 30*time.Second)
	} else {
		wait(ctx, 2*time.Second)
	}
}

func wait(ctx context.Context, d time.Duration) {
	select {
	case <-ctx.Done():
	case <-time.After(d):
	}
}

// KeepOllamaRunning starts `ollama serve` whenever the local Ollama at baseURL isn't answering.
// Ollama usually starts with its own app at login, but HomeLLM runs as a service from boot,
// before anyone logs in (on a headless box, nobody ever does) - which once left a PC with
// HomeLLM up and chat down. Only for an Ollama on this machine: a remote LLM server is
// someone else's to run.
func KeepOllamaRunning(ctx context.Context, baseURL string) {
	u, err := url.Parse(baseURL)
	if err != nil || !isLoopback(u.Hostname()) {
		return
	}
	KeepRunning(ctx, Helper{
		Name: "Ollama",
		Up:   func() bool { return answers(baseURL + "/api/version") },
		Command: func(ctx context.Context) *exec.Cmd {
			bin := findOllama()
			if bin == "" {
				return nil
			}
			cmd := exec.CommandContext(ctx, bin, "serve")
			cmd.Env = append(os.Environ(), "OLLAMA_HOST="+u.Host)
			return cmd
		},
	})
}

// KeepComfyUIRunning runs the ComfyUI install in dir (made by deploy/install-comfyui-unix.sh,
// or a Windows portable build) whenever the local ComfyUI at baseURL isn't answering.
func KeepComfyUIRunning(ctx context.Context, baseURL, dir string, log io.Writer, extraArgs []string) {
	u, err := url.Parse(baseURL)
	if err != nil || !isLoopback(u.Hostname()) || dir == "" {
		return
	}
	KeepRunning(ctx, Helper{
		Name: "ComfyUI",
		Up:   func() bool { return answers(baseURL + "/system_stats") },
		Log:  log,
		Command: func(ctx context.Context) *exec.Cmd {
			python, main := ComfyUIPaths(dir)
			if python == "" {
				return nil
			}
			port := u.Port()
			if port == "" {
				port = "80"
			}
			args := append([]string{"-s", main, "--listen", "127.0.0.1", "--port", port, "--disable-auto-launch"}, extraArgs...)
			cmd := exec.CommandContext(ctx, python, args...)
			cmd.Dir = filepath.Dir(main)
			cmd.Env = append(os.Environ(),
				// Let ops PyTorch's Metal backend lacks fall back to the CPU instead of failing.
				"PYTORCH_ENABLE_MPS_FALLBACK=1",
				// On a Mac the GPU uses main memory. PyTorch's default lets Metal allocate up to
				// 1.7x the recommended working set, i.e. into swap: a job too big for the
				// machine (Wan 14B on 36 GB) then freezes the whole Mac until it dies. At 1.0 the
				// job fails with an out-of-memory error instead. The low watermark (default 1.4)
				// must not be above it, or PyTorch refuses to free memory at all.
				"PYTORCH_MPS_HIGH_WATERMARK_RATIO=1.0",
				"PYTORCH_MPS_LOW_WATERMARK_RATIO=0.8")
			return cmd
		},
	})
}

// ComfyUIPaths finds the Python and main.py of a ComfyUI install: a git checkout with its own
// .venv (macOS, Linux) or a Windows portable build (python_embeded, ComfyUI\main.py).
func ComfyUIPaths(dir string) (python, main string) {
	layouts := [][2]string{
		{filepath.Join(dir, ".venv", "bin", "python"), filepath.Join(dir, "main.py")},
		{filepath.Join(dir, ".venv", "Scripts", "python.exe"), filepath.Join(dir, "main.py")},
		{filepath.Join(dir, "python_embeded", "python.exe"), filepath.Join(dir, "ComfyUI", "main.py")},
	}
	for _, l := range layouts {
		if isFile(l[0]) && isFile(l[1]) {
			return l[0], l[1]
		}
	}
	return "", ""
}

// KeepStudioRunning runs HomeLLM Studio (the homellm-studio program) on addr, using the
// ComfyUI, Ollama and HomeLLM on this machine directly.
func KeepStudioRunning(ctx context.Context, bin, addr, comfyURL, ollamaURL, controlURL string, log io.Writer) {
	KeepRunning(ctx, Helper{
		Name: "Studio",
		Up:   func() bool { return answers("http://" + addr + "/api/status") },
		Log:  log,
		Command: func(ctx context.Context) *exec.Cmd {
			if !isFile(bin) {
				return nil
			}
			return exec.CommandContext(ctx, bin, "-comfy", comfyURL, "-ollama", ollamaURL, "-control", controlURL, "-addr", addr, "-no-open")
		},
	})
}

func answers(u string) bool {
	c := http.Client{Timeout: 2 * time.Second}
	resp, err := c.Get(u)
	if err != nil {
		return false
	}
	resp.Body.Close()
	return resp.StatusCode == http.StatusOK
}

func isFile(p string) bool {
	fi, err := os.Stat(p)
	return err == nil && !fi.IsDir()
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
		if isFile(c) {
			return c
		}
	}
	return ""
}
