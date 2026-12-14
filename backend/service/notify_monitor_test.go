package service

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/docker/docker/api/types"
	"github.com/docker/docker/api/types/events"

	"rabbit-panel/middleware"
	"rabbit-panel/model"
	"rabbit-panel/repository"
)

type fakeShowdoc struct {
	mu       sync.Mutex
	messages []struct {
		Token   string
		Title   string
		Content string
	}
	failNext bool
}

func (f *fakeShowdoc) server(t *testing.T) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Title   string `json:"title"`
			Content string `json:"content"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		f.mu.Lock()
		fail := f.failNext
		f.failNext = false
		if !fail {
			f.messages = append(f.messages, struct {
				Token   string
				Title   string
				Content string
			}{
				Token:   strings.TrimPrefix(r.URL.Path, "/push/"),
				Title:   body.Title,
				Content: body.Content,
			})
		}
		f.mu.Unlock()
		if fail {
			w.WriteHeader(http.StatusBadGateway)
			return
		}
		_, _ = w.Write([]byte(`{"error_code":0,"error_message":"ok"}`))
	}))
	t.Cleanup(srv.Close)
	return srv
}

func (f *fakeShowdoc) count() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.messages)
}

func newTestNotifyService(t *testing.T, showdocURL string) (*NotifyService, *repository.SQLiteRepository) {
	t.Helper()
	dir := t.TempDir()
	sqliteRepo, err := repository.NewSQLiteRepository(filepath.Join(dir, "auth.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = sqliteRepo.Close() })

	svc := NewNotifyService()
	svc.path = filepath.Join(dir, "notify.json")
	svc.pushHost = showdocURL + "/push/"
	svc.SetAlertRepository(sqliteRepo)
	_, err = svc.Save(NotifyConfig{
		Enabled:         true,
		Token:           "TestToken12345678",
		AllContainers:   true,
		ExitNonZero:     true,
		Unhealthy:       true,
		RestartStorm:    true,
		Recovery:        true,
		CooldownMinutes: 10,
	})
	if err != nil {
		t.Fatal(err)
	}
	return svc, sqliteRepo
}

func TestNotifyAlertEngine_ExitNonZeroCooldownOOMAndExpectedStop(t *testing.T) {
	fake := &fakeShowdoc{}
	srv := fake.server(t)
	svc, _ := newTestNotifyService(t, srv.URL)

	baseTime := time.Date(2026, 12, 15, 0, 0, 0, 0, time.Local)
	svc.nowFunc = func() time.Time { return baseTime }

	// 1. 正常退出（exitCode=0）不触发告警
	svc.HandleEvent(context.Background(), ContainerAlertEvent{
		NodeID: "master:3958", NodeName: "master-152",
		ContainerID: "aaa111222333444", ContainerName: "api",
		Action: "die", ExitCode: 0, Timestamp: baseTime,
	})
	if fake.count() != 0 {
		t.Fatalf("exitCode=0 should not alert, got %d", fake.count())
	}

	// 2. 面板主动停止后被强杀（137）不误报
	svc.MarkExpectedStop("aaa111222333444")
	svc.HandleEvent(context.Background(), ContainerAlertEvent{
		NodeID: "master:3958", NodeName: "master-152",
		ContainerID: "aaa111222333444", ContainerName: "api",
		Action: "die", ExitCode: 137, Timestamp: baseTime.Add(2 * time.Second),
	})
	if fake.count() != 0 {
		t.Fatalf("expected manual stop should not alert, got %d", fake.count())
	}

	// 3. OOM + die 合并为单条 OOM 告警
	svc.HandleEvent(context.Background(), ContainerAlertEvent{
		NodeID: "master:3958", NodeName: "master-152",
		ContainerID: "bbb111222333444", ContainerName: "worker-app",
		Action: "oom", Timestamp: baseTime.Add(5 * time.Second),
	})
	svc.HandleEvent(context.Background(), ContainerAlertEvent{
		NodeID: "master:3958", NodeName: "master-152",
		ContainerID: "bbb111222333444", ContainerName: "worker-app",
		Action: "die", ExitCode: 137, Timestamp: baseTime.Add(6 * time.Second),
	})
	if fake.count() != 1 {
		t.Fatalf("expected 1 merged OOM alert, got %d", fake.count())
	}
	if !strings.Contains(fake.messages[0].Title, "OOM") {
		t.Fatalf("expected OOM in title, got %q", fake.messages[0].Title)
	}

	// 4. 冷却期内（10 分钟内）同容器再次非零退出被抑制
	svc.HandleEvent(context.Background(), ContainerAlertEvent{
		NodeID: "master:3958", NodeName: "master-152",
		ContainerID: "bbb111222333444", ContainerName: "worker-app",
		Action: "die", ExitCode: 1, Timestamp: baseTime.Add(2 * time.Minute),
	})
	if fake.count() != 1 {
		t.Fatalf("cooldown should suppress second exit alert, got %d", fake.count())
	}

	// 5. 超过冷却期（11 分钟后）重新告警
	svc.HandleEvent(context.Background(), ContainerAlertEvent{
		NodeID: "master:3958", NodeName: "master-152",
		ContainerID: "bbb111222333444", ContainerName: "worker-app",
		Action: "die", ExitCode: 1, Timestamp: baseTime.Add(11 * time.Minute),
	})
	if fake.count() != 2 {
		t.Fatalf("expected alert after cooldown expired, got %d", fake.count())
	}

	// 验证告警历史落库
	hist, err := svc.History(10)
	if err != nil {
		t.Fatal(err)
	}
	if len(hist) != 2 || hist[0].Status != "sent" || hist[0].EventType != AlertEventExitNonZero {
		t.Fatalf("unexpected alert history: %+v", hist)
	}
}

func TestNotifyAlertEngine_UnhealthyRecoveryAndRestartStorm(t *testing.T) {
	fake := &fakeShowdoc{}
	srv := fake.server(t)
	svc, _ := newTestNotifyService(t, srv.URL)

	base := time.Date(2026, 12, 15, 1, 0, 0, 0, time.Local)
	svc.nowFunc = func() time.Time { return base }

	// 未曾告警的容器发 healthy 不应误发恢复通知
	svc.HandleEvent(context.Background(), ContainerAlertEvent{
		NodeID: "w1", NodeName: "worker-153", ContainerName: "web",
		Action: "health_status: healthy", Timestamp: base,
	})
	if fake.count() != 0 {
		t.Fatalf("unexpected recovery without prior alert: %d", fake.count())
	}

	// unhealthy -> healthy 触发 1 条失败 + 1 条恢复
	svc.HandleEvent(context.Background(), ContainerAlertEvent{
		NodeID: "w1", NodeName: "worker-153", ContainerName: "web",
		Action: "health_status: unhealthy", Timestamp: base.Add(10 * time.Second),
	})
	svc.HandleEvent(context.Background(), ContainerAlertEvent{
		NodeID: "w1", NodeName: "worker-153", ContainerName: "web",
		Action: "health_status: healthy", Timestamp: base.Add(30 * time.Second),
	})
	if fake.count() != 2 {
		t.Fatalf("expected unhealthy + recovery (2 alerts), got %d", fake.count())
	}
	if !strings.Contains(fake.messages[1].Title, "恢复正常") {
		t.Fatalf("expected recovery title, got %q", fake.messages[1].Title)
	}

	// 5 分钟内连续 3 次 die 触发 restart_storm；紧跟 1 秒内的自动重启不误报恢复，10 秒后的启动才报恢复
	for i := 0; i < 3; i++ {
		svc.HandleEvent(context.Background(), ContainerAlertEvent{
			NodeID: "w2", NodeName: "worker-154", ContainerName: "flaky",
			Action: "die", ExitCode: 1, Timestamp: base.Add(time.Duration(i*30) * time.Second),
		})
	}
	// 应触发 1 条 exit_nonzero + 1 条 restart_storm（共 +2）
	if fake.count() != 4 {
		t.Fatalf("expected exit_nonzero + restart_storm (total 4), got %d", fake.count())
	}

	// 2 秒后被 Docker 自动拉起 -> 不应报恢复
	svc.HandleEvent(context.Background(), ContainerAlertEvent{
		NodeID: "w2", NodeName: "worker-154", ContainerName: "flaky",
		Action: "start", Timestamp: base.Add(62 * time.Second),
	})
	if fake.count() != 4 {
		t.Fatalf("fast restart (<5s) should not fire recovery, got %d", fake.count())
	}

	// 15 秒后启动 -> 触发恢复
	svc.HandleEvent(context.Background(), ContainerAlertEvent{
		NodeID: "w2", NodeName: "worker-154", ContainerName: "flaky",
		Action: "start", Timestamp: base.Add(75 * time.Second),
	})
	if fake.count() != 5 {
		t.Fatalf("expected recovery after quiet interval, got %d", fake.count())
	}
}

func TestNotifyAlertEngine_SelectedContainersScope(t *testing.T) {
	fake := &fakeShowdoc{}
	srv := fake.server(t)
	svc, _ := newTestNotifyService(t, srv.URL)

	_, err := svc.Save(NotifyConfig{
		Enabled:         true,
		Token:           "", // keep saved
		AllContainers:   false,
		Containers:      []string{"redis-prod"},
		ExitNonZero:     true,
		CooldownMinutes: 10,
	})
	if err != nil {
		t.Fatal(err)
	}

	svc.HandleEvent(context.Background(), ContainerAlertEvent{
		NodeID: "m1", NodeName: "master", ContainerName: "other-box",
		Action: "die", ExitCode: 2,
	})
	if fake.count() != 0 {
		t.Fatalf("unselected container should not alert, got %d", fake.count())
	}

	svc.HandleEvent(context.Background(), ContainerAlertEvent{
		NodeID: "m1", NodeName: "master", ContainerName: "/redis-prod",
		Action: "die", ExitCode: 2,
	})
	if fake.count() != 1 {
		t.Fatalf("selected container should alert, got %d", fake.count())
	}
}

type fakeEventDockerRepo struct {
	repository.IDockerRepository
	msgCh chan events.Message
	errCh chan error
}

func (m *fakeEventDockerRepo) Events(ctx context.Context, _ types.EventsOptions) (<-chan events.Message, <-chan error) {
	return m.msgCh, m.errCh
}

func TestContainerEventWatcher_WorkerForwardsToMaster(t *testing.T) {
	t.Setenv("NODE_ALLOW_LOOPBACK", "true")

	secret := "test-node-secret-32-chars-minimum!"
	received := make(chan ContainerAlertEvent, 1)
	master := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/nodes/events" {
			http.NotFound(w, r)
			return
		}
		nodeID := r.Header.Get("X-Node-ID")
		nodeTok := r.Header.Get("X-Node-Token")
		if !middleware.ValidateNodeRequestToken(nodeID, nodeTok, secret, r.Method, r.URL.Path, r.URL.RawQuery) {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		var ev ContainerAlertEvent
		if err := json.NewDecoder(r.Body).Decode(&ev); err != nil {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		received <- ev
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"status":"success"}`))
	}))
	defer master.Close()

	dockerRepo := &fakeEventDockerRepo{
		msgCh: make(chan events.Message, 4),
		errCh: make(chan error, 1),
	}
	watcher := NewContainerEventWatcher(dockerRepo, NewNotifyService(), model.ModeWorker, "worker-153:3958", "worker-153", master.URL, "", secret)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	watcher.Start(ctx)

	dockerRepo.msgCh <- events.Message{
		Action: "die",
		Actor: events.Actor{
			ID: "abcdef1234567890",
			Attributes: map[string]string{
				"name":     "redis-worker",
				"image":    "redis:7",
				"exitCode": "137",
			},
		},
		Time: time.Now().Unix(),
	}

	select {
	case ev := <-received:
		if ev.NodeID != "worker-153:3958" || ev.ContainerName != "redis-worker" || ev.ExitCode != 137 {
			t.Fatalf("unexpected forwarded event: %+v", ev)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("timeout waiting for worker event forwarded to master")
	}

	stopCtx, stopCancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer stopCancel()
	watcher.Stop(stopCtx)
}
