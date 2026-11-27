package main

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io/fs"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/wweng/homellm/internal/home"
)

// Settings live in a JSON file whose keys are the flag names, e.g.
//
//	{"signal": "wss://…/prod", "model": "gemma3:12b", "images": "comfyui",
//	 "app": ["dubbing=http://127.0.0.1:8000"]}
//
// so a service needs no long command line. Precedence: built-in defaults, then the file, then
// flags given on the command line. The default file is <user config dir>/HomeLLM/config.json:
// ~/Library/Application Support/HomeLLM on macOS, ~/.config/HomeLLM on Linux and
// %AppData%\HomeLLM on Windows.

// DefaultSignalURL is the hosted signalling server that `homellm init` sets up.
const DefaultSignalURL = "wss://it8qx5mjlk.execute-api.ap-southeast-2.amazonaws.com/prod"

// appDir is HomeLLM's per-user folder for its config file and log.
func appDir() string {
	dir, err := os.UserConfigDir()
	if err != nil {
		home, _ := os.UserHomeDir()
		dir = filepath.Join(home, ".config")
	}
	return filepath.Join(dir, "HomeLLM")
}

func defaultConfigPath() string { return filepath.Join(appDir(), "config.json") }

// applyConfig sets every flag the file names that wasn't given on the command line. A missing
// file is only an error when it was asked for explicitly.
func applyConfig(fset *flag.FlagSet, path string, explicit bool) error {
	data, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) && !explicit {
		return nil
	}
	if err != nil {
		return err
	}
	var settings map[string]any
	if err := json.Unmarshal(data, &settings); err != nil {
		return fmt.Errorf("%s: %w", path, err)
	}
	given := map[string]bool{}
	fset.Visit(func(f *flag.Flag) { given[f.Name] = true })
	keys := make([]string, 0, len(settings))
	for k := range settings {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		if k == "config" || given[k] {
			continue
		}
		f := fset.Lookup(k)
		if f == nil {
			return fmt.Errorf("%s: unknown setting %q (settings are the flag names; see homellm -h)", path, k)
		}
		values := []any{settings[k]}
		if list, ok := settings[k].([]any); ok {
			values = list // repeatable flags, like "app"
		}
		for _, v := range values {
			var s string
			switch v := v.(type) {
			case string:
				s = v
			case bool:
				s = strconv.FormatBool(v)
			case float64:
				s = strconv.FormatFloat(v, 'f', -1, 64)
			default:
				return fmt.Errorf("%s: setting %q has an unsupported value", path, k)
			}
			if err := f.Value.Set(s); err != nil {
				return fmt.Errorf("%s: setting %q: %w", path, k, err)
			}
		}
	}
	return nil
}

// runInit implements `homellm init`: writes a starter config file for the hosted signalling
// server and the Ollama model found on this machine, unless one exists.
func runInit(args []string) {
	fset := flag.NewFlagSet("init", flag.ExitOnError)
	path := fset.String("config", defaultConfigPath(), "where to write the settings")
	signalURL := fset.String("signal", DefaultSignalURL, "signalling server")
	force := fset.Bool("force", false, "overwrite an existing file")
	fset.Parse(args)

	if _, err := os.Stat(*path); err == nil && !*force {
		fmt.Printf("%s already exists (use -force to replace it).\n", *path)
		return
	}
	name, _ := os.Hostname()
	settings := map[string]any{
		"signal": *signalURL,
		"name":   name,
		"llm":    "ollama",
		"model":  pickOllamaModel(),
	}
	// A shared folder the chat can work in (and only there).
	if userHome, err := os.UserHomeDir(); err == nil {
		dir := filepath.Join(userHome, "HomeLLM Files")
		if os.MkdirAll(dir, 0o755) == nil {
			settings["files-dir"] = dir
		}
	}
	// Picture and video making, and Studio, when ComfyUI (deploy/install-comfyui-unix.sh) and
	// homellm-studio are installed next to HomeLLM.
	if dir := filepath.Join(appDir(), "ComfyUI"); comfyInstalled(dir) {
		settings["comfy-dir"] = dir
		settings["images"] = "comfyui"
		settings["videos"] = "comfyui"
		if runtime.GOOS == "darwin" {
			// Metal counts all memory as GPU memory, so ComfyUI widens fp8 weights to 16-bit:
			// twice the memory, and ~5x slower once that swaps. Keep them fp8.
			settings["comfy-args"] = "--fp8_e4m3fn-unet --fp8_e4m3fn-text-enc"
		}
		// Photo restyling, when its model (install-comfyui-unix.sh kontext) is there.
		if isFile(filepath.Join(dir, "models", "diffusion_models", home.DefaultFluxKontext.Model)) {
			settings["restyle"] = "comfyui"
		}
	}
	if exe, err := os.Executable(); err == nil {
		studio := filepath.Join(filepath.Dir(exe), "homellm-studio"+filepath.Ext(exe))
		if fi, err := os.Stat(studio); err == nil && !fi.IsDir() {
			settings["studio"] = studio
		}
	}
	data, _ := json.MarshalIndent(settings, "", "  ")
	if err := os.MkdirAll(filepath.Dir(*path), 0o755); err != nil {
		fatal("creating the config folder", err)
	}
	if err := os.WriteFile(*path, append(data, '\n'), 0o600); err != nil {
		fatal("writing the config", err)
	}
	fmt.Printf("Wrote %s:\n%s\n", *path, data)
	fmt.Println("Next: `homellm service install` to run it in the background, then `homellm code` to pair a browser.")
}

// pickOllamaModel prefers a model already pulled into the local Ollama.
func pickOllamaModel() string {
	const fallback = "gemma3:12b"
	c := http.Client{Timeout: 2 * time.Second}
	resp, err := c.Get("http://127.0.0.1:11434/api/tags")
	if err != nil {
		return fallback
	}
	defer resp.Body.Close()
	var tags struct {
		Models []struct {
			Name string `json:"name"`
		} `json:"models"`
	}
	if json.NewDecoder(resp.Body).Decode(&tags) != nil || len(tags.Models) == 0 {
		return fallback
	}
	for _, m := range tags.Models {
		if m.Name == fallback {
			return fallback
		}
	}
	return tags.Models[0].Name
}

func comfyInstalled(dir string) bool {
	python, _ := home.ComfyUIPaths(dir)
	return python != ""
}

func isFile(p string) bool {
	fi, err := os.Stat(p)
	return err == nil && !fi.IsDir()
}

// wan14bMinMemory: the two Wan 14B experts plus the text encoder are ~34 GB. On a Mac, where
// the GPU shares main memory, less than this swaps for ~18 minutes and gives black frames.
const wan14bMinMemory = 48 << 30

// pickWan chooses the chat's image-to-video model: Wan 14B, unless this is a Mac too small for
// it or only the 5B model is installed in comfyDir (an empty comfyDir means "don't know").
func pickWan(comfyDir string) home.WanVideo {
	have := func(name string) bool {
		return comfyDir == "" || isFile(filepath.Join(comfyDir, "models", "diffusion_models", name))
	}
	small := have(home.DefaultWan5B.Single)
	if !small {
		return home.DefaultWanVideo
	}
	if !have(home.DefaultWanVideo.HighModel) || (runtime.GOOS == "darwin" && macMemory() < wan14bMinMemory) {
		return home.DefaultWan5B
	}
	return home.DefaultWanVideo
}

// macMemory is the Mac's physical memory in bytes (0 if unknown).
func macMemory() uint64 {
	out, err := exec.Command("sysctl", "-n", "hw.memsize").Output()
	if err != nil {
		return 0
	}
	n, _ := strconv.ParseUint(strings.TrimSpace(string(out)), 10, 64)
	return n
}
