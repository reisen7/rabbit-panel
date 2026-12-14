package service

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/docker/docker/api/types"

	"rabbit-panel/model"
	"rabbit-panel/repository"
)

func TestNodeTransportSingleton(t *testing.T) {
	t1 := NodeTransport()
	t2 := NodeTransport()
	if t1 == nil || t2 == nil {
		t.Fatal("NodeTransport returned nil")
	}
	if t1 != t2 {
		t.Fatal("NodeTransport should return a cached singleton *http.Transport")
	}
	if t1.ForceAttemptHTTP2 {
		t.Fatal("NodeTransport must disable ForceAttemptHTTP2 for WebSocket compatibility")
	}
	if t1.MaxIdleConns <= 0 || t1.MaxIdleConnsPerHost <= 0 {
		t.Fatalf("unexpected idle pool config: MaxIdleConns=%d MaxIdleConnsPerHost=%d", t1.MaxIdleConns, t1.MaxIdleConnsPerHost)
	}
}

type countingDockerRepo struct {
	repository.IDockerRepository
	listCalls  atomic.Int32
	containers []types.Container
}

func (m *countingDockerRepo) ContainerList(context.Context, types.ContainerListOptions) ([]types.Container, error) {
	m.listCalls.Add(1)
	return m.containers, nil
}

func TestComposeListProjectsSingleContainerList(t *testing.T) {
	t.Chdir(t.TempDir())
	fileRepo := repository.NewFileRepository()
	if err := fileRepo.EnsureComposeDir(); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"app-a", "app-b", "app-c", "app-d"} {
		if err := fileRepo.CreateComposeProject(name, "services:\n  web:\n    image: nginx\n"); err != nil {
			t.Fatal(err)
		}
	}

	dockerRepo := &countingDockerRepo{
		containers: []types.Container{
			{ID: "111111111111", State: "running", Labels: map[string]string{"com.docker.compose.project": "app-a", "com.docker.compose.service": "web"}},
			{ID: "222222222222", State: "running", Labels: map[string]string{"com.docker.compose.project": "app-b", "com.docker.compose.service": "web"}},
			{ID: "333333333333", State: "exited", Labels: map[string]string{"com.docker.compose.project": "app-b", "com.docker.compose.service": "db"}},
			{ID: "444444444444", State: "exited", Labels: map[string]string{"com.docker.compose.project": "app-c", "com.docker.compose.service": "web"}},
		},
	}

	svc := NewComposeService(dockerRepo, fileRepo)
	projects, err := svc.ListProjectsWithContext(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if calls := dockerRepo.listCalls.Load(); calls != 1 {
		t.Fatalf("expected 1 ContainerList call for 4 projects, got %d", calls)
	}

	statusByName := make(map[string]string, len(projects))
	for _, p := range projects {
		statusByName[p.Name] = p.Status
	}
	if statusByName["app-a"] != "running" || statusByName["app-b"] != "partial" || statusByName["app-c"] != "stopped" || statusByName["app-d"] != "stopped" {
		t.Fatalf("unexpected compose statuses: %+v", statusByName)
	}
}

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

func TestWorkerSingleReportPerTickAndReregister(t *testing.T) {
	t.Setenv("NODE_ALLOW_LOOPBACK", "true")

	prevInterval := workerReportInterval
	workerReportInterval = 30 * time.Millisecond
	t.Cleanup(func() { workerReportInterval = prevInterval })

	var (
		mu             sync.Mutex
		calls          []string
		failNextHB     = true
		reregisteredCh = make(chan struct{}, 1)
	)
	master := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		calls = append(calls, r.URL.Path)
		switch r.URL.Path {
		case "/api/nodes/register":
			regCount := 0
			for _, c := range calls {
				if c == "/api/nodes/register" {
					regCount++
				}
			}
			mu.Unlock()
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"status":"success"}`))
			if regCount >= 2 {
				select {
				case reregisteredCh <- struct{}{}:
				default:
				}
			}
		case "/api/nodes/heartbeat":
			shouldFail := failNextHB
			failNextHB = false
			mu.Unlock()
			if shouldFail {
				// 模拟 Master 重启后丢失该节点记录，返回 404 触发立即重注册
				w.WriteHeader(http.StatusNotFound)
				_, _ = w.Write([]byte(`{"error":"节点未注册"}`))
				return
			}
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"status":"success"}`))
		default:
			mu.Unlock()
			http.NotFound(w, r)
		}
	}))
	defer master.Close()

	dockerRepo := &countingDockerRepo{}
	ns := NewNodeService(dockerRepo, repository.NewCacheRepository(), model.ModeWorker, "test-node-secret-32-chars-minimum!", "worker-test:3958", "0.0.0.0", "3958")

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	ns.StartWorkerWithContext(ctx, master.URL, "worker-test", "127.0.0.1:3958", "")

	select {
	case <-reregisteredCh:
	case <-time.After(3 * time.Second):
		t.Fatal("timeout waiting for worker register -> heartbeat(404) -> re-register flow")
	}

	stopCtx, stopCancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer stopCancel()
	ns.StopWorker(stopCtx)

	mu.Lock()
	snapshot := append([]string(nil), calls...)
	mu.Unlock()

	// 期望序列前缀：第 1 周期仅 register（不发冗余 heartbeat），第 2 周期发 heartbeat（遇 404 立刻回退 register）
	if len(snapshot) < 3 {
		t.Fatalf("expected at least 3 calls, got %v", snapshot)
	}
	if snapshot[0] != "/api/nodes/register" || snapshot[1] != "/api/nodes/heartbeat" || snapshot[2] != "/api/nodes/register" {
		t.Fatalf("unexpected call sequence: %v", snapshot)
	}
}
