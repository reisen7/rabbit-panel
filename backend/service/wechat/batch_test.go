package wechat

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	model "rabbit-panel/model/agent"
)

type batchAgent struct {
	calls  []string
	cancel context.CancelFunc
}

func (a *batchAgent) Complete(_ context.Context, msg string, _ []model.ChatMessage) (string, error) {
	a.calls = append(a.calls, msg)
	if msg == "second" && a.cancel != nil {
		a.cancel()
		return "", context.Canceled
	}
	return "reply", nil
}
func TestInterruptedBatchRetainsCursorAndDeduplicatesOnRestart(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { _, _ = w.Write([]byte(`{"ret":0}`)) }))
	defer server.Close()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	a := &batchAgent{cancel: cancel}
	p := filepath.Join(t.TempDir(), "wechat.json")
	s := newWeChatService(a, p)
	s.store.Token = "token"
	s.store.UserID = "user"
	s.store.BaseURL = server.URL
	s.store.Cursor = "old"
	if err := s.persistLocked(); err != nil {
		t.Fatal(err)
	}
	msg := func(id int64, text string) wireMessage {
		return wireMessage{MessageID: id, FromUserID: "user", MessageType: 1, ContextToken: "ctx", ItemList: []wireItem{{Type: 1, TextItem: &wireTextItem{Text: text}}}}
	}
	batch := updatesBody{Buf: "new", Msgs: []wireMessage{msg(1, "first"), msg(2, "second"), msg(3, "third")}}
	if err := s.processBatch(ctx, "token", batch); !errors.Is(err, context.Canceled) {
		t.Fatalf("err=%v", err)
	}
	a2 := &batchAgent{}
	restarted := newWeChatService(a2, p)
	if restarted.store.Cursor != "old" || !restarted.hasProcessed(1) || restarted.hasProcessed(2) {
		t.Fatalf("restored store=%+v", restarted.store)
	}
	if err := restarted.processBatch(context.Background(), "token", batch); err != nil {
		t.Fatal(err)
	}
	if len(a2.calls) != 2 || a2.calls[0] != "second" || a2.calls[1] != "third" {
		t.Fatalf("replayed calls=%v", a2.calls)
	}
	if got := newWeChatService(nil, p).store.Cursor; got != "new" {
		t.Fatalf("committed cursor=%q", got)
	}
}
func TestProcessedIDsBoundedAndPersisted(t *testing.T) {
	p := filepath.Join(t.TempDir(), "wechat.json")
	s := newWeChatService(nil, p)
	s.store.Token = "token"
	for i := int64(1); i <= processedMessageLimit; i++ {
		s.store.ProcessedIDs = append(s.store.ProcessedIDs, i)
	}
	if err := s.persistProcessed(processedMessageLimit+1, "token"); err != nil {
		t.Fatal(err)
	}
	s2 := newWeChatService(nil, p)
	if len(s2.store.ProcessedIDs) != processedMessageLimit || s2.hasProcessed(1) || !s2.hasProcessed(2) || !s2.hasProcessed(processedMessageLimit+1) {
		t.Fatal("oldest ID was not evicted")
	}
}

func TestSkippedAndProcessedMessagesDoNotRewriteUnchangedStore(t *testing.T) {
	p := filepath.Join(t.TempDir(), "wechat.json")
	agent := &batchAgent{}
	s := newWeChatService(agent, p)
	s.store.Token = "token"
	s.store.UserID = "user"
	s.store.Cursor = "current"
	s.store.ContextTokens["user"] = "current-context"
	s.store.ProcessedIDs = []int64{1}
	if err := s.persistLocked(); err != nil {
		t.Fatal(err)
	}
	past := time.Unix(1_000_000_000, 0)
	if err := os.Chtimes(p, past, past); err != nil {
		t.Fatal(err)
	}
	batch := updatesBody{Buf: "current", Msgs: []wireMessage{
		{MessageID: 1, FromUserID: "user", MessageType: 1, ContextToken: "stale-context"},
		{MessageID: 2, FromUserID: "other", MessageType: 1},
		{MessageID: 3, FromUserID: "user", MessageType: 1, GroupID: "group", ContextToken: "group-context"},
		{MessageID: 4, FromUserID: "user", MessageType: 1, MessageState: 1},
		{MessageID: 5, ToUserID: "user", MessageType: 2, ContextToken: "outbound-context"},
		{MessageID: 6, MessageType: 1},
	}}
	if err := s.processBatch(t.Context(), "token", batch); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(p)
	if err != nil {
		t.Fatal(err)
	}
	if !info.ModTime().Equal(past) || len(s.store.ProcessedIDs) != 1 || s.store.ContextTokens["user"] != "current-context" || len(agent.calls) != 0 {
		t.Fatalf("skipped messages changed store: mtime=%v ids=%v context=%q agent calls=%v",
			info.ModTime(), s.store.ProcessedIDs, s.store.ContextTokens["user"], agent.calls)
	}
}

func TestBatchRetriesDirtyStoreBeforeSkippingInMemoryProcessedID(t *testing.T) {
	p := filepath.Join(t.TempDir(), "wechat.json")
	s := newWeChatService(nil, p)
	s.store.Token = "token"
	s.rememberContextInMemory("user", "ctx")
	s.appendHistoryInMemory("user", "question", "answer")
	if err := os.Mkdir(p, 0700); err != nil {
		t.Fatal(err)
	}
	if err := s.persistProcessed(9, "token"); err == nil || !s.store.dirty {
		t.Fatalf("expected dirty store after disk failure, got err=%v dirty=%v", err, s.store.dirty)
	}
	if err := os.Remove(p); err != nil {
		t.Fatal(err)
	}
	batch := updatesBody{Msgs: []wireMessage{{MessageID: 9, FromUserID: "user", MessageType: 1}}}
	if err := s.processBatch(t.Context(), "token", batch); err != nil {
		t.Fatal(err)
	}
	restarted := newWeChatService(nil, p)
	if !restarted.hasProcessed(9) || restarted.store.ContextTokens["user"] != "ctx" || len(restarted.history("user")) != 2 || s.store.dirty {
		t.Fatalf("dirty store was not flushed: restored=%+v dirty=%v", restarted.store, s.store.dirty)
	}
}
