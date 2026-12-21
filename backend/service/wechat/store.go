package wechat

import (
	"encoding/json"
	"errors"
	"log"
	"os"
	"path/filepath"
	"slices"

	"rabbit-panel/internal/atomicfile"
	model "rabbit-panel/model/agent"
)

type wechatStore struct {
	Token         string                         `json:"token,omitempty"`
	BaseURL       string                         `json:"base_url,omitempty"`
	AccountID     string                         `json:"account_id,omitempty"`
	UserID        string                         `json:"user_id,omitempty"`
	SavedAt       string                         `json:"saved_at,omitempty"`
	ProcessedIDs  []int64                        `json:"processed_ids,omitempty"`
	Cursor        string                         `json:"cursor,omitempty"`
	ContextTokens map[string]string              `json:"context_tokens,omitempty"`
	History       map[string][]model.ChatMessage `json:"history,omitempty"`
	dirty         bool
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
	if len(s.store.ProcessedIDs) > processedMessageLimit {
		s.store.ProcessedIDs = s.store.ProcessedIDs[len(s.store.ProcessedIDs)-processedMessageLimit:]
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
	if err := atomicfile.Write(s.path, data, 0o600); err != nil {
		return err
	}
	s.store.dirty = false
	return nil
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

func (s *Service) rememberContextInMemory(userID, token string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if token == "" || s.store.ContextTokens[userID] == token {
		return
	}
	if s.store.ContextTokens == nil {
		s.store.ContextTokens = map[string]string{}
	}
	s.store.ContextTokens[userID] = token
	s.store.dirty = true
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
	s.store.dirty = true
}

const processedMessageLimit = 2000

func (s *Service) hasProcessed(id int64) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return id != 0 && slices.Contains(s.store.ProcessedIDs, id)
}

// Persist completed messages independently of the batch cursor so that an
// interrupted batch can be replayed without running completed agent calls again.
func (s *Service) persistProcessed(id int64, token string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.store.Token != token {
		return errSessionExpired
	}
	if id != 0 && !slices.Contains(s.store.ProcessedIDs, id) {
		s.store.ProcessedIDs = append(s.store.ProcessedIDs, id)
		if len(s.store.ProcessedIDs) > processedMessageLimit {
			s.store.ProcessedIDs = s.store.ProcessedIDs[len(s.store.ProcessedIDs)-processedMessageLimit:]
		}
		s.store.dirty = true
	}
	if !s.store.dirty {
		return nil
	}
	return s.persistLocked()
}

func (s *Service) commitCursor(cursor, token string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.store.Token != token {
		return errSessionExpired
	}
	previous := s.store.Cursor
	if previous == cursor {
		return nil
	}
	s.store.Cursor = cursor
	if err := s.persistLocked(); err != nil {
		s.store.Cursor = previous
		return err
	}
	return nil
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
