package home

import (
	"bufio"
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

// Image is a decoded image attached to a message.
type Image struct {
	MIME string
	Data []byte
}

// LLMMessage is one conversation turn with its images already resolved.
type LLMMessage struct {
	Role    string
	Content string
	Images  []Image
	// savedImages, for a turn of a saved chat: the pictures' file names in the ChatStore.
	// Images then holds empty placeholders (so trimming can count them) until they're read.
	savedImages []string
}

// Backend generates a streamed reply. onDelta is called for each piece of text in order;
// returning an error from it stops generation.
type Backend interface {
	Stream(ctx context.Context, model string, msgs []LLMMessage, onDelta func(string) error) error
	DefaultModel() string
	Vision() bool
}

// ChatBackend is implemented by backends that can do more for a chat reply than plain
// generation (tool calls, see FileTools). Other uses (writing an image prompt) keep Stream.
type ChatBackend interface {
	StreamChat(ctx context.Context, model string, msgs []LLMMessage, onDelta func(string) error) error
}

// Unloader is implemented by LLM backends that can free their GPU memory on request, so the
// image model can load (see gpuArbiter).
type Unloader interface {
	Unload(ctx context.Context) error
}

// Ollama talks to Ollama's OpenAI-compatible endpoint. Any server exposing
// /v1/chat/completions with SSE streaming (llama.cpp's llama-server, vLLM, LM Studio) works too.
type Ollama struct {
	BaseURL string // e.g. http://127.0.0.1:11434
	Model   string
	// HasVision says whether Model accepts images; it's reported to the phone so it can hide
	// the attach button. Ollama doesn't expose this through the OpenAI API.
	HasVision bool
	Client    *http.Client
	// Files, if set, gives chat replies tools to work with one folder (-files-dir).
	Files *FileTools
}

func (o *Ollama) DefaultModel() string { return o.Model }
func (o *Ollama) Vision() bool         { return o.HasVision }

func (o *Ollama) Stream(ctx context.Context, model string, msgs []LLMMessage, onDelta func(string) error) error {
	_, _, err := o.streamOnce(ctx, model, o.wireMessages(msgs), nil, onDelta)
	return err
}

// maxToolRounds bounds how many times one reply may go back to the model with tool results.
const maxToolRounds = 12

// StreamChat is Stream plus the file tools, when -files-dir is set: whenever the model asks
// for tools, run them, show the user a one-line note for each, and ask it again with the
// results, until it answers in plain text.
func (o *Ollama) StreamChat(ctx context.Context, model string, msgs []LLMMessage, onDelta func(string) error) error {
	if o.Files == nil {
		return o.Stream(ctx, model, msgs, onDelta)
	}
	wire := o.wireMessages(msgs)
	sys := o.Files.SystemPrompt()
	if len(wire) > 0 && wire[0].Role == "system" {
		if c, ok := wire[0].Content.(string); ok {
			wire[0].Content = c + "\n\n" + sys
		}
	} else {
		wire = append([]wireMessage{{Role: "system", Content: sys}}, wire...)
	}
	tools := o.Files.Defs()
	for round := 0; ; round++ {
		if round == maxToolRounds {
			tools = nil // last round: make it answer
		}
		text, calls, err := o.streamOnce(ctx, model, wire, tools, onDelta)
		if err != nil || len(calls) == 0 {
			return err
		}
		wire = append(wire, wireMessage{Role: "assistant", Content: text, ToolCalls: calls})
		var notes []string
		for _, c := range calls {
			result, note := o.Files.Call(c.Function.Name, c.Function.Arguments)
			if note != "" {
				notes = append(notes, note)
			}
			wire = append(wire, wireMessage{Role: "tool", ToolCallID: c.ID, Name: c.Function.Name, Content: result})
		}
		if len(notes) > 0 {
			lead := "\n\n"
			if text == "" && round == 0 {
				lead = ""
			}
			if err := onDelta(lead + strings.Join(notes, "\n") + "\n\n"); err != nil {
				return err
			}
		}
	}
}

type wireMessage struct {
	Role       string     `json:"role"`
	Content    any        `json:"content"`
	ToolCalls  []toolCall `json:"tool_calls,omitempty"`
	ToolCallID string     `json:"tool_call_id,omitempty"`
	Name       string     `json:"name,omitempty"`
}

type toolCall struct {
	Index    int    `json:"index"`
	ID       string `json:"id"`
	Type     string `json:"type"`
	Function struct {
		Name      string `json:"name"`
		Arguments string `json:"arguments"`
	} `json:"function"`
}

func (o *Ollama) wireMessages(msgs []LLMMessage) []wireMessage {
	type imageURL struct {
		URL string `json:"url"`
	}
	type part struct {
		Type     string    `json:"type"`
		Text     string    `json:"text,omitempty"`
		ImageURL *imageURL `json:"image_url,omitempty"`
	}
	out := make([]wireMessage, 0, len(msgs))
	for _, m := range msgs {
		if len(m.Images) == 0 {
			out = append(out, wireMessage{Role: m.Role, Content: m.Content})
			continue
		}
		parts := []part{{Type: "text", Text: m.Content}}
		for _, img := range m.Images {
			uri := "data:" + img.MIME + ";base64," + base64.StdEncoding.EncodeToString(img.Data)
			parts = append(parts, part{Type: "image_url", ImageURL: &imageURL{URL: uri}})
		}
		out = append(out, wireMessage{Role: m.Role, Content: parts})
	}
	return out
}

// streamOnce runs one completion, streaming its text to onDelta, and returns the text and any
// tool calls the model made (OpenAI streams them in pieces, by index).
func (o *Ollama) streamOnce(ctx context.Context, model string, msgs []wireMessage, tools []ToolDef, onDelta func(string) error) (string, []toolCall, error) {
	if model == "" {
		model = o.Model
	}
	body := struct {
		Model    string        `json:"model"`
		Stream   bool          `json:"stream"`
		Messages []wireMessage `json:"messages"`
		Tools    []ToolDef     `json:"tools,omitempty"`
	}{Model: model, Stream: true, Messages: msgs, Tools: tools}
	payload, err := json.Marshal(body)
	if err != nil {
		return "", nil, err
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, strings.TrimRight(o.BaseURL, "/")+"/v1/chat/completions", bytes.NewReader(payload))
	if err != nil {
		return "", nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	client := o.Client
	if client == nil {
		client = http.DefaultClient
	}
	resp, err := client.Do(req)
	if err != nil {
		return "", nil, fmt.Errorf("calling LLM: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		msg, _ := io.ReadAll(io.LimitReader(resp.Body, 2048))
		return "", nil, fmt.Errorf("LLM returned %s: %s", resp.Status, strings.TrimSpace(string(msg)))
	}

	var text strings.Builder
	var calls []toolCall
	sc := bufio.NewScanner(resp.Body)
	sc.Buffer(make([]byte, 64*1024), 8<<20)
	for sc.Scan() {
		data, ok := strings.CutPrefix(sc.Text(), "data: ")
		if !ok {
			continue
		}
		if data == "[DONE]" {
			return text.String(), calls, nil
		}
		var ev struct {
			Choices []struct {
				Delta struct {
					Content   string     `json:"content"`
					ToolCalls []toolCall `json:"tool_calls"`
				} `json:"delta"`
			} `json:"choices"`
			Error *struct {
				Message string `json:"message"`
			} `json:"error"`
		}
		if err := json.Unmarshal([]byte(data), &ev); err != nil {
			continue
		}
		if ev.Error != nil {
			return "", nil, fmt.Errorf("LLM error: %s", ev.Error.Message)
		}
		if len(ev.Choices) == 0 {
			continue
		}
		d := ev.Choices[0].Delta
		for _, tc := range d.ToolCalls {
			i := len(calls)
			for j := range calls {
				if calls[j].Index == tc.Index {
					i = j
				}
			}
			if i == len(calls) {
				tc.Type = "function"
				calls = append(calls, tc)
				continue
			}
			if tc.ID != "" {
				calls[i].ID = tc.ID
			}
			calls[i].Function.Name += tc.Function.Name
			calls[i].Function.Arguments += tc.Function.Arguments
		}
		if d.Content != "" {
			text.WriteString(d.Content)
			if err := onDelta(d.Content); err != nil {
				return "", nil, err
			}
		}
	}
	if err := sc.Err(); err != nil {
		return "", nil, err
	}
	return text.String(), calls, ctx.Err()
}

// Unload asks Ollama to drop every model it has loaded right away (keep_alive 0), instead of
// after OLLAMA_KEEP_ALIVE. Uses Ollama's own API: the OpenAI-compatible one has no equivalent.
func (o *Ollama) Unload(ctx context.Context) error {
	client := o.Client
	if client == nil {
		client = http.DefaultClient
	}
	base := strings.TrimRight(o.BaseURL, "/")
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, base+"/api/ps", nil)
	if err != nil {
		return err
	}
	resp, err := client.Do(req)
	if err != nil {
		return fmt.Errorf("listing loaded models: %w", err)
	}
	var ps struct {
		Models []struct {
			Name string `json:"name"`
		} `json:"models"`
	}
	err = json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&ps)
	resp.Body.Close()
	if err != nil {
		return fmt.Errorf("listing loaded models: %w", err)
	}
	for _, m := range ps.Models {
		body, _ := json.Marshal(map[string]any{"model": m.Name, "keep_alive": 0})
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, base+"/api/generate", bytes.NewReader(body))
		if err != nil {
			return err
		}
		req.Header.Set("Content-Type", "application/json")
		resp, err := client.Do(req)
		if err != nil {
			return fmt.Errorf("unloading %s: %w", m.Name, err)
		}
		io.Copy(io.Discard, resp.Body)
		resp.Body.Close()
	}
	return nil
}

// Mock echoes the last user message back word by word. It lets the whole pipeline (pairing,
// WebRTC, streaming, images, cancel) be tested without installing a model.
type Mock struct{}

func (Mock) DefaultModel() string { return "mock" }
func (Mock) Vision() bool         { return true }

func (Mock) Stream(ctx context.Context, _ string, msgs []LLMMessage, onDelta func(string) error) error {
	last := LLMMessage{}
	if len(msgs) > 0 {
		last = msgs[len(msgs)-1]
	}
	reply := "You said: " + last.Content
	for i, img := range last.Images {
		reply += fmt.Sprintf(" [image %d: %s, %d bytes]", i+1, img.MIME, len(img.Data))
	}
	if len(msgs) > 1 {
		reply += fmt.Sprintf(" (and I can see %d earlier messages)", len(msgs)-1)
	}
	for i, w := range strings.SplitAfter(reply, " ") {
		if i > 0 {
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(40 * time.Millisecond):
			}
		}
		if err := onDelta(w); err != nil {
			return err
		}
	}
	return nil
}
