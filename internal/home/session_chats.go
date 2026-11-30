package home

import (
	"context"
	"fmt"
	"time"

	"github.com/wweng/homellm/protocol"
)

// savedImageSendTimeout bounds sending a reopened chat's pictures to the phone.
const savedImageSendTimeout = 2 * time.Minute

// withSavedHistory puts a saved chat's earlier turns in front of the new ones. Their pictures
// are only counted here; loadSavedImages reads the ones still needed after trimming.
func (s *session) withSavedHistory(chatID string, newTurns []LLMMessage) ([]LLMMessage, error) {
	ch, _, err := s.agent.cfg.Chats.Get(s.userID, chatID)
	if err != nil {
		return nil, fmt.Errorf("reading the chat: %w", err)
	}
	out := make([]LLMMessage, 0, len(ch.Messages)+len(newTurns))
	for _, t := range ch.Messages {
		out = append(out, LLMMessage{Role: t.Role, Content: t.Content, Images: make([]Image, len(t.Images)), savedImages: t.Images})
	}
	return append(out, newTurns...), nil
}

func (s *session) loadSavedImages(chatID string, msgs []LLMMessage) error {
	for i := range msgs {
		for j, name := range msgs[i].savedImages {
			img, err := s.agent.cfg.Chats.Image(s.userID, chatID, name)
			if err != nil {
				return fmt.Errorf("reading a picture from the chat: %w", err)
			}
			msgs[i].Images[j] = img
		}
	}
	return nil
}

// saveTurns saves the user's new turns (with their pictures) to the chat.
func (s *session) saveTurns(chatID string, resolved []LLMMessage) error {
	turns := make([]StoredTurn, 0, len(resolved))
	images := map[int][]Image{}
	for i, m := range resolved {
		role := m.Role
		if role != "assistant" && role != "system" {
			role = "user"
		}
		turns = append(turns, StoredTurn{Role: role, Content: m.Content})
		if len(m.Images) > 0 {
			images[i] = m.Images
		}
	}
	return s.agent.cfg.Chats.Append(s.userID, chatID, turns, images)
}

func (s *session) sendChatList() {
	chats, err := s.agent.cfg.Chats.List(s.userID)
	if err != nil {
		s.log.Warn("listing chats failed", "err", err)
		return
	}
	s.send(s.chat, protocol.Peer{Type: protocol.PeerChatList, Chats: chats})
}

// onChatHistory handles chat_list, chat_open, chat_delete and chat_rename.
func (s *session) onChatHistory(m protocol.Peer) {
	chats := s.agent.cfg.Chats
	if chats == nil {
		s.send(s.chat, protocol.Peer{Type: protocol.PeerError, ID: m.ID, Message: "this home server doesn't save chats"})
		return
	}
	fail := func(err error) {
		s.log.Warn("chat history request failed", "type", m.Type, "chat", m.Chat, "err", err)
		s.send(s.chat, protocol.Peer{Type: protocol.PeerError, ID: m.ID, Message: err.Error()})
	}
	switch m.Type {
	case protocol.PeerChatList:
		s.sendChatList()
	case protocol.PeerChatDelete:
		if err := chats.Delete(s.userID, m.Chat); err != nil {
			fail(err)
			return
		}
		s.sendChatList()
	case protocol.PeerChatRename:
		if err := chats.Rename(s.userID, m.Chat, m.Title); err != nil {
			fail(err)
			return
		}
		s.sendChatList()
	case protocol.PeerChatOpen:
		ch, _, err := chats.Get(s.userID, m.Chat)
		if err != nil {
			fail(err)
			return
		}
		type file struct {
			id, name string
		}
		var files []file
		out := protocol.Peer{Type: protocol.PeerChatHistory, ID: m.ID, Chat: ch.ID, Title: ch.Title, Messages: []protocol.ChatMessage{}}
		for _, t := range ch.Messages {
			cm := protocol.ChatMessage{Role: t.Role, Content: t.Content}
			for _, name := range t.Images {
				id := "hist-" + randomHex(6)
				cm.ImageIDs = append(cm.ImageIDs, id)
				files = append(files, file{id, name})
			}
			out.Messages = append(out.Messages, cm)
		}
		s.send(s.chat, out)
		ctx, cancel := context.WithTimeout(context.Background(), savedImageSendTimeout)
		defer cancel()
		for _, f := range files {
			img, err := chats.Image(s.userID, ch.ID, f.name)
			if err != nil {
				s.log.Warn("a saved picture is missing", "chat", ch.ID, "file", f.name, "err", err)
				continue
			}
			if err := s.sendFile(ctx, f.id, img); err != nil {
				return
			}
		}
	}
}
