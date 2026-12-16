package schedule_test

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"

	model "rabbit-panel/model/schedule"
	"rabbit-panel/repository/sqlite"
	routes "rabbit-panel/router/schedule"
	"rabbit-panel/service/schedule"
)

type executor struct{}

func (executor) Resolve(context.Context, string) (string, string, error) {
	return strings.Repeat("a", 64), "demo", nil
}
func (executor) Execute(context.Context, model.Task) error { return nil }

func TestScheduleLifecycleAndHistoryPersistAcrossRestart(t *testing.T) {
	gin.SetMode(gin.TestMode)
	path := filepath.Join(t.TempDir(), "db.sqlite")
	var engine *gin.Engine
	boot := func() func() {
		repo, err := sqlite.New(path)
		if err != nil {
			t.Fatal(err)
		}
		ctx, cancel := context.WithCancel(context.Background())
		svc := schedule.New(ctx, repo, executor{})
		svc.Start()
		engine = gin.New()
		routes.Register(engine.Group("/api"), svc)
		return func() { cancel(); svc.Wait(context.Background()); repo.Close() }
	}
	call := func(method, suffix, body string, status int) string {
		t.Helper()
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(method, "/api/schedules"+suffix, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		engine.ServeHTTP(rec, req)
		if rec.Code != status || rec.Header().Get("Cache-Control") != "private, no-store" {
			t.Fatalf("%s %s: %d %s", method, suffix, rec.Code, rec.Body.String())
		}
		return rec.Body.String()
	}
	shutdown := boot()
	defer func() { shutdown() }()
	body := `{"name":"Demo","action":"check","containerId":"aaaaaaaaaaaa","enabled":true,"cron":"0 1 * * *","timezone":"Asia/Shanghai"}`
	call("POST", "/preview", body, 200)
	call("POST", "/preview", "{}", 400)
	call("POST", "", body, 200)
	call("PUT", "/0", body, 400)
	call("PUT", "/1", strings.Replace(body, `"Demo"`, `"Updated","revision":1`, 1), 200)
	call("PATCH", "/1", `{"revision":2}`, 400)
	call("PATCH", "/1", `{"revision":2,"enabled":false}`, 200)
	call("DELETE", "/1?revision=1", "", 409)
	call("POST", "/1/run", `{"revision":3}`, 202)
	deadline := time.Now().Add(2 * time.Second)
	for !strings.Contains(call("GET", "/1/history", "", 200), `"status":"success"`) {
		if time.Now().After(deadline) {
			t.Fatal("manual execution did not finish")
		}
		time.Sleep(5 * time.Millisecond)
	}
	shutdown()
	shutdown = boot()
	var tasks []model.Task
	if err := json.Unmarshal([]byte(call("GET", "", "", 200)), &tasks); err != nil || len(tasks) != 1 || tasks[0].Enabled || tasks[0].LastStatus != "success" || tasks[0].Name != "Updated" {
		t.Fatal(tasks, err)
	}
	call("DELETE", "/1?revision=3", "", 200)
	call("GET", "/1/history", "", 404)
	if got := call("GET", "", "", 200); got != "[]" {
		t.Fatal(got)
	}
}
