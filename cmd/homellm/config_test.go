package main

import (
	"flag"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestApplyConfig(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.json")
	os.WriteFile(path, []byte(`{"signal":"wss://example/prod","model":"gemma3:12b","vision":false,
		"max-concurrent":2,"app":["dubbing=http://127.0.0.1:8000","studio=http://127.0.0.1:8777"]}`), 0o600)

	fs := flag.NewFlagSet("t", flag.ContinueOnError)
	signal := fs.String("signal", "ws://localhost:8090/ws", "")
	model := fs.String("model", "qwen", "")
	vision := fs.Bool("vision", true, "")
	maxc := fs.Int("max-concurrent", 1, "")
	name := fs.String("name", "default-name", "")
	var apps multiFlag
	fs.Var(&apps, "app", "")
	// Given on the command line: beats the file.
	if err := fs.Parse([]string{"-model", "from-flag"}); err != nil {
		t.Fatal(err)
	}
	if err := applyConfig(fs, path, true); err != nil {
		t.Fatal(err)
	}
	if *signal != "wss://example/prod" || *model != "from-flag" || *vision || *maxc != 2 || *name != "default-name" {
		t.Fatalf("signal=%q model=%q vision=%v max=%d name=%q", *signal, *model, *vision, *maxc, *name)
	}
	if strings.Join(apps, ",") != "dubbing=http://127.0.0.1:8000,studio=http://127.0.0.1:8777" {
		t.Fatalf("apps = %v", apps)
	}

	os.WriteFile(path, []byte(`{"modle":"typo"}`), 0o600)
	if err := applyConfig(flag.NewFlagSet("t", flag.ContinueOnError), path, true); err == nil || !strings.Contains(err.Error(), "modle") {
		t.Fatalf("unknown setting not reported: %v", err)
	}
	if err := applyConfig(fs, filepath.Join(dir, "missing.json"), false); err != nil {
		t.Fatalf("a missing default file should be fine: %v", err)
	}
	if err := applyConfig(fs, filepath.Join(dir, "missing.json"), true); err == nil {
		t.Fatal("a missing -config file should be an error")
	}
}
