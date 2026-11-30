package home

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/wweng/homellm/protocol"
)

// ChatStore keeps each user's chat conversations on this computer, so a browser or phone can
// leave and come back to them (and another device of the same user sees them too). Nothing is
// stored anywhere else.
//
// Layout: <Dir>/<user hash>/<chat id>.json, and the pictures sent in a chat next to it in
// <Dir>/<user hash>/<chat id>/<n>.jpg. The user hash (not the Cognito ID itself) keeps folder
// names opaque and safe.
type ChatStore struct {
	Dir string

	mu   sync.Mutex
	last int64 // the last timestamp handed out, so chats changed in one millisecond still sort
}

// StoredChat is one saved conversation.
type StoredChat struct {
	ID       string       `json:"id"`
	Title    string       `json:"title"`
	Created  int64        `json:"created"` // unix milliseconds
	Updated  int64        `json:"updated"`
	Messages []StoredTurn `json:"messages"`
}

// StoredTurn is one saved message. Images are file names in the chat's folder.
type StoredTurn struct {
	Role    string   `json:"role"`
	Content string   `json:"content"`
	Images  []string `json:"images,omitempty"`
	At      int64    `json:"at"`
}

// maxChats caps how many chats one user keeps; the oldest are deleted beyond it.
const maxChats = 200

const maxTitleRunes = 60

var chatIDPattern = regexp.MustCompile(`^[A-Za-z0-9_-]{1,64}$`)

var errBadChatID = errors.New("bad chat id")

// ValidChatID reports whether id is safe to use as a chat's file name.
func ValidChatID(id string) bool { return chatIDPattern.MatchString(id) }

func (c *ChatStore) userDir(userID string) string {
	sum := sha256.Sum256([]byte("homellm-chats-v1\x00" + userID))
	return filepath.Join(c.Dir, hex.EncodeToString(sum[:12]))
}

func (c *ChatStore) chatPath(userID, chatID string) string {
	return filepath.Join(c.userDir(userID), chatID+".json")
}

// List returns the user's chats, most recently updated first.
func (c *ChatStore) List(userID string) ([]protocol.ChatSummary, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.list(userID)
}

func (c *ChatStore) list(userID string) ([]protocol.ChatSummary, error) {
	entries, err := os.ReadDir(c.userDir(userID))
	if errors.Is(err, fs.ErrNotExist) {
		return []protocol.ChatSummary{}, nil
	}
	if err != nil {
		return nil, err
	}
	out := []protocol.ChatSummary{}
	for _, e := range entries {
		id, ok := strings.CutSuffix(e.Name(), ".json")
		if !ok || e.IsDir() || !ValidChatID(id) {
			continue
		}
		ch, err := c.load(userID, id)
		if err != nil {
			continue // a damaged file shouldn't hide every other chat
		}
		out = append(out, protocol.ChatSummary{ID: ch.ID, Title: ch.Title, Updated: ch.Updated})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Updated > out[j].Updated })
	return out, nil
}

// Get loads one chat. A chat that doesn't exist yet is returned empty, with ok false.
func (c *ChatStore) Get(userID, chatID string) (ch StoredChat, ok bool, err error) {
	if !ValidChatID(chatID) {
		return StoredChat{}, false, errBadChatID
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	ch, err = c.load(userID, chatID)
	if errors.Is(err, fs.ErrNotExist) {
		return StoredChat{ID: chatID}, false, nil
	}
	return ch, err == nil, err
}

func (c *ChatStore) load(userID, chatID string) (StoredChat, error) {
	data, err := os.ReadFile(c.chatPath(userID, chatID))
	if err != nil {
		return StoredChat{}, err
	}
	var ch StoredChat
	if err := json.Unmarshal(data, &ch); err != nil {
		return StoredChat{}, fmt.Errorf("chat %s: %w", chatID, err)
	}
	ch.ID = chatID
	return ch, nil
}

// Append adds turns to a chat, creating it if needed (titled after its first user message).
// images holds the bytes of each turn's pictures, by the turn's index in turns; they're saved
// in the chat's folder and the turn records their file names.
func (c *ChatStore) Append(userID, chatID string, turns []StoredTurn, images map[int][]Image) error {
	if !ValidChatID(chatID) {
		return errBadChatID
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	ch, err := c.load(userID, chatID)
	if errors.Is(err, fs.ErrNotExist) {
		ch, err = StoredChat{ID: chatID, Created: c.stamp()}, nil
	}
	if err != nil {
		return err
	}
	if err := os.MkdirAll(c.userDir(userID), 0o700); err != nil {
		return err
	}
	for i, t := range turns {
		if t.At == 0 {
			t.At = c.stamp()
		}
		for _, img := range images[i] {
			name, err := c.saveImage(userID, chatID, img)
			if err != nil {
				return err
			}
			t.Images = append(t.Images, name)
		}
		ch.Messages = append(ch.Messages, t)
		if ch.Title == "" && t.Role == "user" {
			ch.Title = chatTitle(t.Content, len(t.Images) > 0)
		}
	}
	ch.Updated = c.stamp()
	if err := c.save(userID, ch); err != nil {
		return err
	}
	return c.prune(userID)
}

func (c *ChatStore) saveImage(userID, chatID string, img Image) (string, error) {
	dir := filepath.Join(c.userDir(userID), chatID)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	ext := ".jpg"
	switch img.MIME {
	case "image/png":
		ext = ".png"
	case "image/webp":
		ext = ".webp"
	}
	sum := sha256.Sum256(img.Data)
	name := hex.EncodeToString(sum[:8]) + ext
	if err := os.WriteFile(filepath.Join(dir, name), img.Data, 0o600); err != nil {
		return "", err
	}
	return name, nil
}

// Image reads one picture saved in a chat.
func (c *ChatStore) Image(userID, chatID, name string) (Image, error) {
	if !ValidChatID(chatID) || name != filepath.Base(name) || strings.HasPrefix(name, ".") {
		return Image{}, errBadChatID
	}
	data, err := os.ReadFile(filepath.Join(c.userDir(userID), chatID, name))
	if err != nil {
		return Image{}, err
	}
	mime := "image/jpeg"
	switch filepath.Ext(name) {
	case ".png":
		mime = "image/png"
	case ".webp":
		mime = "image/webp"
	}
	return Image{MIME: mime, Data: data}, nil
}

// Rename changes a chat's title.
func (c *ChatStore) Rename(userID, chatID, title string) error {
	if !ValidChatID(chatID) {
		return errBadChatID
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	ch, err := c.load(userID, chatID)
	if err != nil {
		return err
	}
	if t := chatTitle(title, false); t != "" {
		ch.Title = t
	}
	return c.save(userID, ch)
}

// Delete removes a chat and its pictures. Deleting a chat that isn't there is not an error.
func (c *ChatStore) Delete(userID, chatID string) error {
	if !ValidChatID(chatID) {
		return errBadChatID
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.delete(userID, chatID)
}

func (c *ChatStore) delete(userID, chatID string) error {
	err := os.Remove(c.chatPath(userID, chatID))
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return os.RemoveAll(filepath.Join(c.userDir(userID), chatID))
}

func (c *ChatStore) save(userID string, ch StoredChat) error {
	data, err := json.MarshalIndent(ch, "", " ")
	if err != nil {
		return err
	}
	// Write then rename, so a crash mid-write never leaves a half-written chat.
	path := c.chatPath(userID, ch.ID)
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, data, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

func (c *ChatStore) prune(userID string) error {
	chats, err := c.list(userID)
	if err != nil || len(chats) <= maxChats {
		return err
	}
	for _, old := range chats[maxChats:] {
		if err := c.delete(userID, old.ID); err != nil {
			return err
		}
	}
	return nil
}

// chatTitle is a chat's name: the start of its first message, on one line.
func chatTitle(text string, hasImage bool) string {
	t := strings.Join(strings.Fields(text), " ")
	if t == "" {
		if hasImage {
			return "Picture"
		}
		return ""
	}
	if utf8.RuneCountInString(t) > maxTitleRunes {
		r := []rune(t)
		t = strings.TrimSpace(string(r[:maxTitleRunes])) + "…"
	}
	return t
}

// stamp is the time in unix milliseconds, always later than the one before. c.mu must be held.
func (c *ChatStore) stamp() int64 {
	c.last = max(time.Now().UnixMilli(), c.last+1)
	return c.last
}
