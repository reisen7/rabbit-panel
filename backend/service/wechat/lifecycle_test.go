package wechat

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	model "rabbit-panel/model/agent"
)

func TestWeChatCloseSendsNotifyStopWithoutClearingToken(t *testing.T) {
	service, fake, _ := newILinkService(t, "login")
	service.mu.Lock()
	service.store.Token = "tok-1234567890abcd"
	service.store.BaseURL = service.apiBase
	service.store.UserID = "user-1"
	if err := service.persistLocked(); err != nil {
		service.mu.Unlock()
		t.Fatal(err)
	}
	service.mu.Unlock()

	service.restore()
	waitUntil(t, func() bool { return service.Status().Online })

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	service.Close(ctx)

	select {
	case <-fake.stopped:
	default:
		t.Fatal("Close should wait for pollLoop to send notifystop")
	}

	// Close 与 Unbind 不同：不应清空已保存的 Token，确保重启后自动重连
	if !service.Status().Linked {
		t.Fatal("Close must preserve linked token on disk")
	}
	data, err := os.ReadFile(service.path)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), "tok-1234567890abcd") {
		t.Fatalf("persisted wechat.json lost token after Close: %s", string(data))
	}
}

type blockingAgent struct {
	canceled atomic.Bool
}

func (a *blockingAgent) Complete(ctx context.Context, _ string, _ []model.ChatMessage) (string, error) {
	<-ctx.Done()
	a.canceled.Store(true)
	return "", ctx.Err()
}

func TestWeChatAgentTimeout(t *testing.T) {
	agent := &blockingAgent{}
	svc := newWeChatService(agent, filepath.Join(t.TempDir(), "wechat.json"))
	svc.agentTimeout = 80 * time.Millisecond
	svc.store.UserID = "user-1"
	svc.store.Token = "" // skip HTTP reply

	start := time.Now()
	svc.handleIncoming(context.Background(), wireMessage{
		MessageID:   99,
		FromUserID:  "user-1",
		MessageType: 1,
		ItemList:    []wireItem{{Type: 1, TextItem: &wireTextItem{Text: "慢请求"}}},
	})
	elapsed := time.Since(start)
	if !agent.canceled.Load() {
		t.Fatal("expected blocking agent context to be canceled by agentTimeout")
	}
	if elapsed > 2*time.Second {
		t.Fatalf("handleIncoming blocked too long: %v", elapsed)
	}
}
