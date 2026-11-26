package home

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestKeepOllamaRunningLeavesRemoteServersAlone(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()
	done := make(chan struct{})
	go func() { KeepOllamaRunning(ctx, "http://192.168.1.50:11434"); close(done) }()
	select {
	case <-done: // returned at once: not ours to start
	case <-time.After(100 * time.Millisecond):
		t.Fatal("tried to manage a remote Ollama")
	}
	for host, want := range map[string]bool{"127.0.0.1": true, "localhost": true, "::1": true, "10.0.0.2": false} {
		if isLoopback(host) != want {
			t.Errorf("isLoopback(%q) != %v", host, want)
		}
	}
}

func TestComfyUIPaths(t *testing.T) {
	touch := func(p string) {
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, nil, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	empty := t.TempDir()
	if py, _ := ComfyUIPaths(empty); py != "" {
		t.Errorf("found ComfyUI in an empty folder: %s", py)
	}

	venv := t.TempDir() // install-comfyui-unix.sh
	touch(filepath.Join(venv, ".venv", "bin", "python"))
	touch(filepath.Join(venv, "main.py"))
	if py, main := ComfyUIPaths(venv); py != filepath.Join(venv, ".venv", "bin", "python") || main != filepath.Join(venv, "main.py") {
		t.Errorf("venv layout: %q %q", py, main)
	}

	portable := t.TempDir() // ComfyUI_windows_portable
	touch(filepath.Join(portable, "python_embeded", "python.exe"))
	touch(filepath.Join(portable, "ComfyUI", "main.py"))
	if py, main := ComfyUIPaths(portable); py != filepath.Join(portable, "python_embeded", "python.exe") || main != filepath.Join(portable, "ComfyUI", "main.py") {
		t.Errorf("portable layout: %q %q", py, main)
	}
}
