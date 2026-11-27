package home

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestFileToolsStayInsideTheFolder(t *testing.T) {
	base := t.TempDir()
	dir := filepath.Join(base, "shared")
	secret := filepath.Join(base, "secret.txt")
	os.WriteFile(secret, []byte("do not read"), 0o644)
	ft := &FileTools{Dir: dir}

	if res, note := ft.Call("write_file", `{"path":"notes/plan.md","content":"# Plan\n"}`); !strings.HasPrefix(res, "ok") || !strings.Contains(note, "Created notes/plan.md") {
		t.Fatalf("write: %q %q", res, note)
	}
	if res, _ := ft.Call("read_file", `{"path":"notes/plan.md"}`); res != "# Plan\n" {
		t.Fatalf("read: %q", res)
	}
	if _, note := ft.Call("write_file", `{"path":"notes/plan.md","content":"v2"}`); !strings.Contains(note, "Updated") {
		t.Errorf("overwrite note: %q", note)
	}
	if res, _ := ft.Call("list_files", `{"path":""}`); !strings.Contains(res, "notes/") {
		t.Errorf("list: %q", res)
	}
	if res, _ := ft.Call("make_folder", `{"path":"a/b/c"}`); !strings.HasPrefix(res, "ok") {
		t.Errorf("mkdir: %q", res)
	}

	os.Symlink(base, filepath.Join(dir, "out")) // a link leading out of the folder
	for _, c := range []struct{ tool, args string }{
		{"read_file", `{"path":"../secret.txt"}`},
		{"read_file", `{"path":"notes/../../secret.txt"}`},
		{"read_file", fmt.Sprintf(`{"path":%q}`, secret)},
		{"read_file", `{"path":"out/secret.txt"}`},
		{"list_files", `{"path":"out"}`},
		{"list_files", `{"path":".."}`},
		{"write_file", `{"path":"../escaped.txt","content":"x"}`},
		{"write_file", `{"path":"out/escaped.txt","content":"x"}`},
		{"make_folder", `{"path":"out/newdir"}`},
		{"delete_file", `{"path":"notes/plan.md"}`},
	} {
		res, _ := ft.Call(c.tool, c.args)
		if !strings.HasPrefix(res, "error") || strings.Contains(res, "do not read") {
			t.Errorf("%s %s: got %q, want an error", c.tool, c.args, res)
		}
	}
	if _, err := os.Stat(filepath.Join(base, "escaped.txt")); err == nil {
		t.Error("a write escaped the folder")
	}
	if _, err := os.Stat(filepath.Join(base, "newdir")); err == nil {
		t.Error("a folder was made outside")
	}
	if _, err := os.Stat(filepath.Join(dir, "notes", "plan.md")); err != nil {
		t.Error("delete_file is not a tool, but the file is gone")
	}
}

// A fake OpenAI-compatible server: the first request gets a tool call (streamed in pieces),
// the second, with the tool result, a plain answer.
func TestStreamChatRunsTools(t *testing.T) {
	dir := t.TempDir()
	round := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		round++
		var body strings.Builder
		buf := make([]byte, 1<<16)
		for {
			n, err := r.Body.Read(buf)
			body.Write(buf[:n])
			if err != nil {
				break
			}
		}
		w.Header().Set("Content-Type", "text/event-stream")
		if round == 1 {
			if !strings.Contains(body.String(), `"write_file"`) || !strings.Contains(body.String(), "shared folder") {
				t.Errorf("first request lacks the tools or the system prompt: %s", body.String())
			}
			fmt.Fprint(w, `data: {"choices":[{"delta":{"tool_calls":[{"index":0,"id":"c1","type":"function","function":{"name":"write_file","arguments":"{\"path\":\"hi.txt\","}}]}}]}`+"\n\n")
			fmt.Fprint(w, `data: {"choices":[{"delta":{"tool_calls":[{"index":0,"function":{"arguments":"\"content\":\"hello\"}"}}]}}]}`+"\n\n")
			fmt.Fprint(w, "data: [DONE]\n\n")
			return
		}
		if !strings.Contains(body.String(), `"role":"tool"`) || !strings.Contains(body.String(), "ok: wrote hi.txt") {
			t.Errorf("second request lacks the tool result: %s", body.String())
		}
		fmt.Fprint(w, `data: {"choices":[{"delta":{"content":"Saved it."}}]}`+"\n\n")
		fmt.Fprint(w, "data: [DONE]\n\n")
	}))
	defer srv.Close()

	o := &Ollama{BaseURL: srv.URL, Model: "m", Files: &FileTools{Dir: dir}}
	var out strings.Builder
	err := o.StreamChat(context.Background(), "", []LLMMessage{{Role: "user", Content: "save hello to hi.txt"}}, func(d string) error {
		out.WriteString(d)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if data, _ := os.ReadFile(filepath.Join(dir, "hi.txt")); string(data) != "hello" {
		t.Errorf("file = %q", data)
	}
	if got := out.String(); !strings.Contains(got, "💾 Created hi.txt") || !strings.HasSuffix(got, "Saved it.") {
		t.Errorf("reply = %q", got)
	}
}
