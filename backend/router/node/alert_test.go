package node_test

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"

	"rabbit-panel/config"
	"rabbit-panel/middleware"
	model "rabbit-panel/model/node"
	cacherepo "rabbit-panel/repository/cache"
	"rabbit-panel/repository/sqlite"
	"rabbit-panel/router/node"
	"rabbit-panel/router/notify"
	nodes "rabbit-panel/service/node"
	alerts "rabbit-panel/service/notify"
)

func TestHandleNodeEventAndNotifyHistoryEndpoints(t *testing.T) {
	gin.SetMode(gin.TestMode)
	dir := t.TempDir()

	sqliteRepo, err := sqlite.New(filepath.Join(dir, "auth.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = sqliteRepo.Close() })

	notifySvc := alerts.New()
	notifySvc.SetAlertRepository(sqliteRepo)
	// 启用但故意不配 Token，触发告警时将落库一条 status="failed" 历史，无需外网
	t.Chdir(dir)
	if _, err := notifySvc.Save(alerts.NotifyConfig{
		Enabled:         true,
		AllContainers:   true,
		ExitNonZero:     true,
		CooldownMinutes: 10,
	}); err != nil {
		t.Fatal(err)
	}

	ns := nodes.New(&proxyTestDocker{}, cacherepo.New(), model.ModeMaster, "secret-32-chars-minimum-1234567890", "master:3958", "0.0.0.0", "3958")
	ns.RegisterNode(&model.NodeInfo{
		ID:      "worker-153:3958",
		Name:    "worker-153",
		Address: "192.168.47.153:3958",
		Mode:    model.ModeWorker,
	})

	app := &config.App{
		Mode:          model.ModeMaster,
		NodeSecret:    "secret-32-chars-minimum-1234567890",
		NodeService:   ns,
		NotifyService: notifySvc,
	}
	engine := gin.New()
	node.RegisterWorkerAPI(engine.Group("/api", middleware.NodeAuthMiddleware(app.NodeSecret)), app)
	notify.Register(engine.Group("/api"), app.NotifyService)

	// 1. 伪造其他节点 ID 被拒绝 403
	reqBad := httptest.NewRequest(http.MethodPost, "/api/nodes/events", strings.NewReader(`{"node_id":"worker-999:3958","container_name":"app","action":"die","exit_code":1}`))
	reqBad.Header.Set("Content-Type", "application/json")
	reqBad.Header.Set("X-Node-ID", "worker-153:3958")
	reqBad.Header.Set("X-Node-Token", middleware.GenerateNodeRequestToken("worker-153:3958", app.NodeSecret, http.MethodPost, "/api/nodes/events", ""))
	recBad := httptest.NewRecorder()
	engine.ServeHTTP(recBad, reqBad)
	if recBad.Code != http.StatusForbidden {
		t.Fatalf("mismatched node_id expected 403, got %d: %s", recBad.Code, recBad.Body.String())
	}

	// 2. 合法 Worker 事件触发告警并写入历史
	reqOK := httptest.NewRequest(http.MethodPost, "/api/nodes/events", strings.NewReader(`{"node_id":"worker-153:3958","container_id":"1234567890abcdef","container_name":"crash-app","action":"die","exit_code":137}`))
	reqOK.Header.Set("Content-Type", "application/json")
	reqOK.Header.Set("X-Node-ID", "worker-153:3958")
	reqOK.Header.Set("X-Node-Token", middleware.GenerateNodeRequestToken("worker-153:3958", app.NodeSecret, http.MethodPost, "/api/nodes/events", ""))
	recOK := httptest.NewRecorder()
	engine.ServeHTTP(recOK, reqOK)
	if recOK.Code != http.StatusOK {
		t.Fatalf("valid worker event expected 200, got %d: %s", recOK.Code, recOK.Body.String())
	}

	notifySvc.Close(context.Background()) // drain accepted events before reading history

	// 3. 查询历史应包含该 Worker 节点名与容器名
	recList := httptest.NewRecorder()
	engine.ServeHTTP(recList, httptest.NewRequest(http.MethodGet, "/api/settings/notify/history?limit=10", nil))
	if recList.Code != http.StatusOK {
		t.Fatalf("history GET expected 200, got %d", recList.Code)
	}
	var history []sqlite.NotifyAlertRecord
	if err := json.Unmarshal(recList.Body.Bytes(), &history); err != nil {
		t.Fatal(err)
	}
	if len(history) != 1 || history[0].NodeName != "worker-153" || history[0].ContainerName != "crash-app" || history[0].EventType != alerts.AlertEventExitNonZero {
		t.Fatalf("unexpected history response: %+v", history)
	}

	// 4. 清空历史
	recDel := httptest.NewRecorder()
	engine.ServeHTTP(recDel, httptest.NewRequest(http.MethodDelete, "/api/settings/notify/history", nil))
	if recDel.Code != http.StatusOK {
		t.Fatalf("history DELETE expected 200, got %d", recDel.Code)
	}
	recList2 := httptest.NewRecorder()
	engine.ServeHTTP(recList2, httptest.NewRequest(http.MethodGet, "/api/settings/notify/history", nil))
	if strings.TrimSpace(recList2.Body.String()) != "[]" {
		t.Fatalf("expected empty history after clear, got %s", recList2.Body.String())
	}
}

// A blocked channel is deliberately held until the test releases it. The
// handler must return before that release, even though the HTTP request ends.
type alertRoundTripper func(*http.Request) (*http.Response, error)

func (f alertRoundTripper) RoundTrip(req *http.Request) (*http.Response, error) { return f(req) }
func TestNodeEventRespondsBeforeSlowChannelCompletes(t *testing.T) {
	gin.SetMode(gin.TestMode)
	t.Chdir(t.TempDir())
	svc := alerts.New()
	if _, err := svc.Save(alerts.NotifyConfig{Enabled: true, Token: "TestToken12345678", AllContainers: true, ExitNonZero: true}); err != nil {
		t.Fatal(err)
	}
	started, release := make(chan struct{}), make(chan struct{})
	completed := make(chan error, 1)
	oldTransport := http.DefaultTransport
	http.DefaultTransport = alertRoundTripper(func(req *http.Request) (*http.Response, error) {
		close(started)
		select {
		case <-release:
			completed <- req.Context().Err()
			return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(`{"error_code":0}`)), Header: make(http.Header)}, nil
		case <-req.Context().Done():
			completed <- req.Context().Err()
			return nil, req.Context().Err()
		}
	})
	defer func() { svc.Close(context.Background()); http.DefaultTransport = oldTransport }()
	released := false
	defer func() {
		if !released {
			close(release)
		}
	}()
	ns := nodes.New(&proxyTestDocker{}, cacherepo.New(), model.ModeMaster, "secret", "master:3958", "", "3958")
	engine := gin.New()
	node.RegisterWorkerAPI(engine.Group("/api"), &config.App{NodeService: ns, NotifyService: svc})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	req := httptest.NewRequest(http.MethodPost, "/api/nodes/events", strings.NewReader(`{"node_id":"worker:3958","container_name":"app","action":"die","exit_code":1}`)).WithContext(ctx)
	req.Header.Set("Content-Type", "application/json")
	done := make(chan int, 1)
	go func() { rec := httptest.NewRecorder(); engine.ServeHTTP(rec, req); done <- rec.Code }()
	select {
	case code := <-done:
		if code != 200 {
			t.Fatalf("status=%d", code)
		}
	case <-time.After(time.Second):
		t.Fatal("slow channel blocked event endpoint")
	}
	cancel()
	select {
	case <-started:
	case <-time.After(time.Second):
		t.Fatal("delivery did not start after request completion")
	}
	close(release)
	released = true
	select {
	case err := <-completed:
		if err != nil {
			t.Fatalf("delivery inherited canceled HTTP context: %v", err)
		}
	case <-time.After(time.Second):
		t.Fatal("delivery did not complete")
	}
}
