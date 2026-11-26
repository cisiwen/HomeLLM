package home

import (
	"context"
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
