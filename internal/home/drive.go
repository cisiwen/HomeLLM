package home

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"sort"
	"strings"
	"unicode/utf8"
)

// FileTools lets the chat model work with files in one folder on this computer (-files-dir):
// list, read, write and create folders, through tool calls. Nothing outside the folder is
// reachable - os.Root refuses "..", absolute paths and symlinks that lead out - and there is
// no delete. Anyone paired with this server, and any text the model reads, can steer the
// model, so the folder is the whole blast radius: don't point it at anything you can't lose.
type FileTools struct {
	Dir string
}

const (
	maxReadBytes  = 200 << 10
	maxWriteBytes = 2 << 20
	maxListItems  = 500
)

// ToolDef is an OpenAI-style function tool definition.
type ToolDef struct {
	Type     string      `json:"type"`
	Function ToolFuncDef `json:"function"`
}

type ToolFuncDef struct {
	Name        string         `json:"name"`
	Description string         `json:"description"`
	Parameters  map[string]any `json:"parameters"`
}

func pathParam(desc string) map[string]any {
	return map[string]any{"type": "string", "description": desc}
}

// Defs describes the tools to the model.
func (t *FileTools) Defs() []ToolDef {
	obj := func(props map[string]any, required ...string) map[string]any {
		return map[string]any{"type": "object", "properties": props, "required": required}
	}
	return []ToolDef{
		{"function", ToolFuncDef{"list_files", "List the files and folders in a folder of the shared folder.",
			obj(map[string]any{"path": pathParam(`Folder path relative to the shared folder; "" or "." for its top`)})}},
		{"function", ToolFuncDef{"read_file", "Read a text file from the shared folder.",
			obj(map[string]any{"path": pathParam("File path relative to the shared folder")}, "path")}},
		{"function", ToolFuncDef{"write_file", "Create or overwrite a text file in the shared folder (its folders are created as needed).",
			obj(map[string]any{"path": pathParam("File path relative to the shared folder"),
				"content": map[string]any{"type": "string", "description": "The whole new content of the file"}}, "path", "content")}},
		{"function", ToolFuncDef{"make_folder", "Create a folder (and any missing parent folders) in the shared folder.",
			obj(map[string]any{"path": pathParam("Folder path relative to the shared folder")}, "path")}},
	}
}

// SystemPrompt tells the model what it can do.
func (t *FileTools) SystemPrompt() string {
	return "You can work with files in a shared folder on the user's computer (" + t.Dir + ") " +
		"using the list_files, read_file, write_file and make_folder tools. Paths are relative to " +
		"that folder. When the user asks you to create, save, change or look at files, use the tools " +
		"instead of saying you can't access their computer; you can't reach anything outside that " +
		"folder, and you can't delete files. After using them, say briefly what you did."
}

// Call runs one tool call and returns its result for the model and a short note for the user
// ("" if nothing worth showing). A failure is returned as the result, so the model can react.
func (t *FileTools) Call(name, args string) (result, note string) {
	var a struct {
		Path    string `json:"path"`
		Content string `json:"content"`
	}
	if strings.TrimSpace(args) != "" {
		if err := json.Unmarshal([]byte(args), &a); err != nil {
			return "error: arguments are not valid JSON: " + err.Error(), ""
		}
	}
	p, err := cleanToolPath(a.Path)
	if err != nil {
		return "error: " + err.Error(), ""
	}
	if err := os.MkdirAll(t.Dir, 0o755); err != nil {
		return "error: " + err.Error(), ""
	}
	root, err := os.OpenRoot(t.Dir)
	if err != nil {
		return "error: " + err.Error(), ""
	}
	defer root.Close()

	switch name {
	case "list_files":
		return t.list(root, p)
	case "read_file":
		if p == "." {
			return "error: give a file path", ""
		}
		info, err := root.Stat(p)
		if err != nil {
			return "error: " + plainErr(err), ""
		}
		if info.IsDir() {
			return "error: " + p + " is a folder; use list_files", ""
		}
		if info.Size() > maxReadBytes {
			return fmt.Sprintf("error: %s is %s, more than the %s that can be read at once", p, size(info.Size()), size(maxReadBytes)), ""
		}
		data, err := root.ReadFile(p)
		if err != nil {
			return "error: " + plainErr(err), ""
		}
		if bytes.IndexByte(data, 0) >= 0 || !utf8.Valid(data) {
			return fmt.Sprintf("error: %s is not a text file (%s)", p, size(info.Size())), ""
		}
		return string(data), "📄 Read " + p
	case "write_file":
		if p == "." {
			return "error: give a file path", ""
		}
		if len(a.Content) > maxWriteBytes {
			return fmt.Sprintf("error: content is more than %s", size(maxWriteBytes)), ""
		}
		if dir := path.Dir(p); dir != "." {
			if err := root.MkdirAll(dir, 0o755); err != nil {
				return "error: " + plainErr(err), ""
			}
		}
		_, statErr := root.Stat(p)
		if err := root.WriteFile(p, []byte(a.Content), 0o644); err != nil {
			return "error: " + plainErr(err), ""
		}
		verb := "Created"
		if statErr == nil {
			verb = "Updated"
		}
		return fmt.Sprintf("ok: wrote %s (%s)", p, size(int64(len(a.Content)))),
			fmt.Sprintf("💾 %s %s (%s)", verb, p, size(int64(len(a.Content))))
	case "make_folder":
		if p == "." {
			return "ok: the shared folder already exists", ""
		}
		if err := root.MkdirAll(p, 0o755); err != nil {
			return "error: " + plainErr(err), ""
		}
		return "ok: created folder " + p, "📁 Created folder " + p
	}
	return "error: no tool called " + name, ""
}

func (t *FileTools) list(root *os.Root, p string) (string, string) {
	f, err := root.Open(p)
	if err != nil {
		return "error: " + plainErr(err), ""
	}
	defer f.Close()
	entries, err := f.ReadDir(maxListItems + 1)
	if err != nil && !errors.Is(err, io.EOF) {
		return "error: " + plainErr(err), ""
	}
	sort.Slice(entries, func(i, j int) bool { return entries[i].Name() < entries[j].Name() })
	var b strings.Builder
	shown := p
	if shown == "." {
		shown = "the shared folder"
	}
	if len(entries) == 0 {
		return shown + " is empty", "📂 Looked in " + shown
	}
	for i, e := range entries {
		if i == maxListItems {
			b.WriteString("… (more not shown)\n")
			break
		}
		if e.IsDir() {
			b.WriteString(e.Name() + "/\n")
			continue
		}
		if info, err := e.Info(); err == nil {
			fmt.Fprintf(&b, "%s (%s)\n", e.Name(), size(info.Size()))
		} else {
			b.WriteString(e.Name() + "\n")
		}
	}
	return b.String(), "📂 Looked in " + shown
}

// cleanToolPath turns the model's path into a clean relative one ("." for the top). os.Root
// is what actually keeps it inside; this just rejects the obvious tries with a clear message.
func cleanToolPath(p string) (string, error) {
	p = strings.ReplaceAll(strings.TrimSpace(p), `\`, "/")
	if strings.HasPrefix(p, "/") || (len(p) > 1 && p[1] == ':') {
		return "", errors.New("use a path relative to the shared folder, not an absolute one")
	}
	if strings.Contains("/"+p+"/", "/../") {
		return "", errors.New(`".." isn't allowed: everything must stay inside the shared folder`)
	}
	if c := path.Clean("/" + p)[1:]; c != "" {
		return c, nil
	}
	return ".", nil
}

func plainErr(err error) string {
	var pe *fs.PathError
	if errors.As(err, &pe) {
		if errors.Is(err, fs.ErrNotExist) {
			return pe.Path + " doesn't exist"
		}
		return pe.Path + ": " + pe.Err.Error()
	}
	return err.Error()
}

func size(n int64) string {
	switch {
	case n >= 1<<20:
		return fmt.Sprintf("%.1f MB", float64(n)/(1<<20))
	case n >= 1<<10:
		return fmt.Sprintf("%.1f KB", float64(n)/(1<<10))
	}
	return fmt.Sprintf("%d bytes", n)
}
