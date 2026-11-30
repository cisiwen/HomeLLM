package home

import (
	"bytes"
	"log/slog"
	"strings"
	"testing"
)

func TestChatStoreKeepsChatsPerUser(t *testing.T) {
	c := &ChatStore{Dir: t.TempDir()}
	pic := Image{MIME: "image/jpeg", Data: []byte("jpeg bytes")}

	if list, err := c.List("alice"); err != nil || len(list) != 0 {
		t.Fatalf("new store lists %v, %v", list, err)
	}
	if err := c.Append("alice", "chat-1", []StoredTurn{{Role: "user", Content: "  What is\nin this   picture?  "}}, map[int][]Image{0: {pic}}); err != nil {
		t.Fatal(err)
	}
	if err := c.Append("alice", "chat-1", []StoredTurn{{Role: "assistant", Content: "A cat."}}, nil); err != nil {
		t.Fatal(err)
	}
	if err := c.Append("alice", "chat-2", []StoredTurn{{Role: "user", Content: strings.Repeat("long ", 40)}}, nil); err != nil {
		t.Fatal(err)
	}

	ch, ok, err := c.Get("alice", "chat-1")
	if err != nil || !ok {
		t.Fatalf("Get: %v %v", ok, err)
	}
	if ch.Title != "What is in this picture?" || len(ch.Messages) != 2 || ch.Messages[1].Content != "A cat." {
		t.Fatalf("chat-1 = %+v", ch)
	}
	if len(ch.Messages[0].Images) != 1 {
		t.Fatalf("picture not recorded: %+v", ch.Messages[0])
	}
	img, err := c.Image("alice", "chat-1", ch.Messages[0].Images[0])
	if err != nil || !bytes.Equal(img.Data, pic.Data) || img.MIME != "image/jpeg" {
		t.Fatalf("Image = %+v, %v", img, err)
	}

	list, _ := c.List("alice")
	if len(list) != 2 || list[0].ID != "chat-2" || !strings.HasSuffix(list[0].Title, "…") {
		t.Fatalf("List = %+v", list)
	}
	if other, _ := c.List("bob"); len(other) != 0 {
		t.Fatalf("bob sees alice's chats: %+v", other)
	}
	if _, ok, _ := c.Get("bob", "chat-1"); ok {
		t.Fatal("bob can open alice's chat")
	}

	if err := c.Rename("alice", "chat-1", "Cat photo"); err != nil {
		t.Fatal(err)
	}
	if ch, _, _ := c.Get("alice", "chat-1"); ch.Title != "Cat photo" {
		t.Fatalf("rename: %q", ch.Title)
	}
	if err := c.Delete("alice", "chat-1"); err != nil {
		t.Fatal(err)
	}
	if list, _ := c.List("alice"); len(list) != 1 {
		t.Fatalf("after delete: %+v", list)
	}
	if _, err := c.Image("alice", "chat-1", ch.Messages[0].Images[0]); err == nil {
		t.Fatal("the deleted chat's picture is still there")
	}
}

func TestChatStoreRejectsUnsafeNames(t *testing.T) {
	c := &ChatStore{Dir: t.TempDir()}
	for _, id := range []string{"", "../x", "a/b", "a.b", strings.Repeat("x", 65)} {
		if err := c.Append("u", id, []StoredTurn{{Role: "user", Content: "hi"}}, nil); err == nil {
			t.Errorf("Append accepted chat id %q", id)
		}
		if _, _, err := c.Get("u", id); err == nil {
			t.Errorf("Get accepted chat id %q", id)
		}
	}
	if err := c.Append("u", "ok", []StoredTurn{{Role: "user", Content: "hi"}}, nil); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"../ok.json", "..", ".hidden"} {
		if _, err := c.Image("u", "ok", name); err == nil {
			t.Errorf("Image accepted %q", name)
		}
	}
}

func TestSavedChatHistoryFeedsTheModel(t *testing.T) {
	store := &ChatStore{Dir: t.TempDir()}
	s := &session{userID: "alice", agent: &Agent{cfg: Config{Chats: store}}, log: slog.Default()}
	pic := Image{MIME: "image/jpeg", Data: []byte("pic")}

	// First turn, with a picture, then the reply.
	first := []LLMMessage{{Role: "user", Content: "What's this?", Images: []Image{pic}}}
	if err := s.saveTurns("c1", first); err != nil {
		t.Fatal(err)
	}
	if err := store.Append("alice", "c1", []StoredTurn{{Role: "assistant", Content: "A cat."}}, nil); err != nil {
		t.Fatal(err)
	}

	// The next request carries only its new turn; the saved ones go in front of it.
	msgs, err := s.withSavedHistory("c1", []LLMMessage{{Role: "user", Content: "What colour is it?"}})
	if err != nil {
		t.Fatal(err)
	}
	if len(msgs) != 3 || msgs[0].Content != "What's this?" || msgs[1].Content != "A cat." || msgs[2].Content != "What colour is it?" {
		t.Fatalf("history = %+v", msgs)
	}
	if len(msgs[0].Images) != 1 || msgs[0].Images[0].Data != nil {
		t.Fatal("saved pictures should be counted but not read before trimming")
	}
	if err := s.loadSavedImages("c1", msgs); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(msgs[0].Images[0].Data, pic.Data) {
		t.Fatalf("picture not loaded: %+v", msgs[0].Images)
	}
}
