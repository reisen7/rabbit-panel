package router

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"

	config2 "rabbit-panel/config"
	"rabbit-panel/middleware"
	"rabbit-panel/model"
	"rabbit-panel/repository"
	"rabbit-panel/service"
)

func TestHandleNodeEventAndNotifyHistoryEndpoints(t *testing.T) {
	gin.SetMode(gin.TestMode)
	dir := t.TempDir()

	sqliteRepo, err := repository.NewSQLiteRepository(filepath.Join(dir, "auth.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = sqliteRepo.Close() })

	notifySvc := service.NewNotifyService()
	notifySvc.SetAlertRepository(sqliteRepo)
	// 启用但故意不配 Token，触发告警时将落库一条 status="failed" 历史，无需外网
	t.Chdir(dir)
	if _, err := notifySvc.Save(service.NotifyConfig{
		Enabled:         true,
		AllContainers:   true,
		ExitNonZero:     true,
		CooldownMinutes: 10,
	}); err != nil {
		t.Fatal(err)
	}

	ns := service.NewNodeService(&p1DockerMock{}, repository.NewCacheRepository(), model.ModeMaster, "secret-32-chars-minimum-1234567890", "master:3958", "0.0.0.0", "3958")
	ns.RegisterNode(&model.NodeInfo{
		ID:      "worker-153:3958",
		Name:    "worker-153",
		Address: "192.168.47.153:3958",
		Mode:    model.ModeWorker,
	})

	app := &config2.App{
		Mode:          model.ModeMaster,
		NodeSecret:    "secret-32-chars-minimum-1234567890",
		NodeService:   ns,
		NotifyService: notifySvc,
	}
	r := &Router{app: app}
	engine := gin.New()
	engine.POST("/api/nodes/events", middleware.NodeAuthMiddleware(app.NodeSecret), r.handleNodeEvent)
	engine.GET("/api/settings/notify/history", r.handleNotifyHistory)
	engine.DELETE("/api/settings/notify/history", r.handleNotifyHistoryClear)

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

	// 3. 查询历史应包含该 Worker 节点名与容器名
	recList := httptest.NewRecorder()
	engine.ServeHTTP(recList, httptest.NewRequest(http.MethodGet, "/api/settings/notify/history?limit=10", nil))
	if recList.Code != http.StatusOK {
		t.Fatalf("history GET expected 200, got %d", recList.Code)
	}
	var history []repository.NotifyAlertRecord
	if err := json.Unmarshal(recList.Body.Bytes(), &history); err != nil {
		t.Fatal(err)
	}
	if len(history) != 1 || history[0].NodeName != "worker-153" || history[0].ContainerName != "crash-app" || history[0].EventType != service.AlertEventExitNonZero {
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
