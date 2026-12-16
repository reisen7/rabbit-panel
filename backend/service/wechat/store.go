package wechat

import (
	"encoding/json"
	"errors"
	"log"
	"os"
	"path/filepath"
	"time"

	"rabbit-panel/internal/atomicfile"
	model "rabbit-panel/model/agent"
)

type wechatStore struct {
	Token         string                         `json:"token,omitempty"`
	BaseURL       string                         `json:"base_url,omitempty"`
	AccountID     string                         `json:"account_id,omitempty"`
	UserID        string                         `json:"user_id,omitempty"`
	SavedAt       string                         `json:"saved_at,omitempty"`
	Cursor        string                         `json:"cursor,omitempty"`
	ContextTokens map[string]string              `json:"context_tokens,omitempty"`
	History       map[string][]model.ChatMessage `json:"history,omitempty"`
}

func newWeChatStore() wechatStore {
	return wechatStore{
		ContextTokens: map[string]string{},
		History:       map[string][]model.ChatMessage{},
	}
}

func (s *Service) load() {
	data, err := os.ReadFile(s.path)
	if err != nil {
		if !errors.Is(err, os.ErrNotExist) {
			log.Printf("[WeChat] load: %v", err)
		}
		return
	}
	var raw map[string]json.RawMessage
	if err := json.Unmarshal(data, &raw); err != nil {
		log.Printf("[WeChat] load: %v", err)
		return
	}
	if _, old := raw["app_id"]; old {
		log.Printf("[WeChat] discard official-account config")
		s.store = newWeChatStore()
		if err := s.persistLocked(); err != nil {
			log.Printf("[WeChat] discard: %v", err)
		}
		return
	}
	if err := json.Unmarshal(data, &s.store); err != nil {
		log.Printf("[WeChat] load: %v", err)
		return
	}
	if s.store.ContextTokens == nil {
		s.store.ContextTokens = map[string]string{}
	}
	if s.store.History == nil {
		s.store.History = map[string][]model.ChatMessage{}
	}
}

func (s *Service) persistLocked() error {
	if err := os.MkdirAll(filepath.Dir(s.path), 0o700); err != nil {
		return err
	}
	data, err := json.MarshalIndent(s.store, "", "  ")
	if err != nil {
		return err
	}
	return atomicfile.Write(s.path, data, 0o600)
}

func (s *Service) flushStore() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.persistLocked(); err != nil {
		log.Printf("[WeChat] save store: %v", err)
	}
}

func (s *Service) creds() (string, string, string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	base := s.store.BaseURL
	if base == "" {
		base = s.apiBase
	}
	return base, s.store.Token, s.store.Cursor
}

func (s *Service) replyCreds(userID string) (string, string, string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	base := s.store.BaseURL
	if base == "" {
		base = s.apiBase
	}
	return base, s.store.Token, s.store.ContextTokens[userID]
}

func (s *Service) setCursorInMemory(cursor string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.store.Cursor == cursor {
		return false
	}
	s.store.Cursor = cursor
	return true
}

func (s *Service) rememberContextInMemory(userID, token string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.store.ContextTokens == nil {
		s.store.ContextTokens = map[string]string{}
	}
	if s.store.ContextTokens[userID] == token {
		return false
	}
	s.store.ContextTokens[userID] = token
	return true
}

func (s *Service) history(userID string) []model.ChatMessage {
	s.mu.Lock()
	defer s.mu.Unlock()
	src := s.store.History[userID]
	out := make([]model.ChatMessage, len(src))
	copy(out, src)
	return out
}

func (s *Service) appendHistoryInMemory(userID, userText, reply string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.store.History == nil {
		s.store.History = map[string][]model.ChatMessage{}
	}
	items := append(s.store.History[userID],
		model.ChatMessage{Role: "user", Content: userText},
		model.ChatMessage{Role: "assistant", Content: reply},
	)
	if len(items) > wechatHistoryLimit {
		items = items[len(items)-wechatHistoryLimit:]
	}
	s.store.History[userID] = items
}

func (s *Service) markSeen(id int64) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := time.Now()
	if len(s.seen) > 256 {
		for key, at := range s.seen {
			if now.Sub(at) > 10*time.Minute {
				delete(s.seen, key)
			}
		}
	}
	if _, ok := s.seen[id]; ok {
		return false
	}
	s.seen[id] = now
	return true
}

func maskSecret(value string) string {
	if value == "" {
		return ""
	}
	if len(value) <= 8 {
		return "****"
	}
	return value[:4] + "****" + value[len(value)-4:]
}
