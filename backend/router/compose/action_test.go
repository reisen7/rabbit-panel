package compose

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"

	"rabbit-panel/middleware"
	filerepo "rabbit-panel/repository/file"
	"rabbit-panel/service/compose"
)

func newComposeActionTestEngine(t *testing.T, runner compose.CommandRunner) (*gin.Engine, *compose.Service) {
	t.Helper()
	gin.SetMode(gin.TestMode)
	t.Chdir(t.TempDir())
	fileRepo := filerepo.New()
	svc := compose.New(&emptyDocker{}, fileRepo, compose.WithCommandRunner(runner))
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		svc.Close(ctx)
	})
	engine := gin.New()
	api := engine.Group("/api")
	api.Use(middleware.AuthMiddleware(composeTestJWT, "/api/auth/login", "/api/health"))
	Register(api, svc)
	return engine, svc
}

func decodeActionState(t *testing.T, rec *httptest.ResponseRecorder) compose.ActionState {
	t.Helper()
	if rec.Code != http.StatusOK {
		t.Fatalf("status code = %d, body = %s", rec.Code, rec.Body.String())
	}
	var state compose.ActionState
	if err := json.Unmarshal(rec.Body.Bytes(), &state); err != nil {
		t.Fatalf("decode ActionState %q: %v", rec.Body.String(), err)
	}
	return state
}

func TestComposeActionStreamsTaskLogsDoneAndExposesStatus(t *testing.T) {
	runner := func(ctx context.Context, dir string, args []string, output io.Writer) error {
		fmt.Fprintln(output, "first line")
		fmt.Fprintln(output, "second line")
		return nil
	}
	engine, _ := newComposeActionTestEngine(t, runner)
	createComposeDemo(t, engine, "services: {}\n")

	idle := httptest.NewRecorder()
	engine.ServeHTTP(idle, composeAuthRequest(t, http.MethodGet, "/api/compose/action/status?project=demo", nil))
	idleState := decodeActionState(t, idle)
	if idleState.Project != "demo" || idleState.Status != "idle" {
		t.Fatalf("unexpected idle state: %+v", idleState)
	}

	rec := httptest.NewRecorder()
	engine.ServeHTTP(rec, composeAuthRequest(t, http.MethodPost, "/api/compose/action", map[string]any{
		"project": "demo", "action": "restart",
	}))
	if rec.Code != http.StatusOK {
		t.Fatalf("action code = %d, body = %s", rec.Code, rec.Body.String())
	}
	if ct := rec.Header().Get("Content-Type"); !strings.Contains(ct, "event-stream") {
		t.Fatalf("content-type = %q", ct)
	}
	taskID := rec.Header().Get("X-Compose-Task-Id")
	if taskID == "" {
		t.Fatal("missing X-Compose-Task-Id header")
	}
	body := rec.Body.String()
	taskEvent := fmt.Sprintf("event: task\ndata: %s\n\n", taskID)
	log1 := "event: log\ndata: first line\n\n"
	log2 := "event: log\ndata: second line\n\n"
	doneEvent := "event: done\ndata: success\n\n"
	for _, marker := range []string{taskEvent, log1, log2, doneEvent} {
		if !strings.Contains(body, marker) {
			t.Fatalf("body missing %q:\n%s", marker, body)
		}
	}
	if strings.Contains(body, "event: error") {
		t.Fatalf("unexpected error event:\n%s", body)
	}
	if !(strings.Index(body, taskEvent) < strings.Index(body, log1) &&
		strings.Index(body, log1) < strings.Index(body, log2) &&
		strings.Index(body, log2) < strings.Index(body, doneEvent)) {
		t.Fatalf("unexpected SSE event order:\n%s", body)
	}

	status := httptest.NewRecorder()
	engine.ServeHTTP(status, composeAuthRequest(t, http.MethodGet, "/api/compose/action/status?project=demo", nil))
	state := decodeActionState(t, status)
	if state.TaskID != taskID || state.Project != "demo" || state.Action != "restart" || state.Status != "success" {
		t.Fatalf("unexpected final state: %+v", state)
	}
	if !strings.Contains(state.Output, "first line") || !strings.Contains(state.Output, "second line") {
		t.Fatalf("unexpected output: %q", state.Output)
	}

	bad := httptest.NewRecorder()
	engine.ServeHTTP(bad, composeAuthRequest(t, http.MethodGet, "/api/compose/action/status?project=..%2fx", nil))
	if bad.Code != http.StatusBadRequest {
		t.Fatalf("invalid project status code = %d, body = %s", bad.Code, bad.Body.String())
	}
}

func TestComposeActionConflictAndDeleteWhileRunning(t *testing.T) {
	started := make(chan struct{})
	release := make(chan struct{})
	runner := func(ctx context.Context, dir string, args []string, output io.Writer) error {
		close(started)
		select {
		case <-release:
			fmt.Fprintln(output, "finished")
			return nil
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	engine, _ := newComposeActionTestEngine(t, runner)
	createComposeDemo(t, engine, "services: {}\n")

	firstReq := composeAuthRequest(t, http.MethodPost, "/api/compose/action", map[string]any{
		"project": "demo", "action": "up",
	})
	firstDone := make(chan *httptest.ResponseRecorder, 1)
	go func() {
		rec := httptest.NewRecorder()
		engine.ServeHTTP(rec, firstReq)
		firstDone <- rec
	}()
	select {
	case <-started:
	case <-time.After(time.Second):
		t.Fatal("first action did not start")
	}

	second := httptest.NewRecorder()
	engine.ServeHTTP(second, composeAuthRequest(t, http.MethodPost, "/api/compose/action", map[string]any{
		"project": "demo", "action": "down",
	}))
	if second.Code != http.StatusConflict {
		t.Fatalf("second action code = %d, body = %s", second.Code, second.Body.String())
	}
	if ct := second.Header().Get("Content-Type"); strings.Contains(ct, "event-stream") {
		t.Fatalf("conflict must not start SSE, content-type = %s", ct)
	}
	var errBody struct {
		Error string `json:"error"`
	}
	if err := json.Unmarshal(second.Body.Bytes(), &errBody); err != nil || !strings.Contains(errBody.Error, compose.ErrActionRunning.Error()) {
		t.Fatalf("conflict body = %s err=%v", second.Body.String(), err)
	}

	deleted := httptest.NewRecorder()
	engine.ServeHTTP(deleted, composeAuthRequest(t, http.MethodPost, "/api/compose/delete", map[string]any{
		"project": "demo",
	}))
	if deleted.Code != http.StatusConflict {
		t.Fatalf("delete during action code = %d, body = %s", deleted.Code, deleted.Body.String())
	}

	running := httptest.NewRecorder()
	engine.ServeHTTP(running, composeAuthRequest(t, http.MethodGet, "/api/compose/action/status?project=demo", nil))
	runningState := decodeActionState(t, running)
	if runningState.Status != "running" || runningState.TaskID == "" {
		t.Fatalf("unexpected running state: %+v", runningState)
	}

	close(release)
	select {
	case rec := <-firstDone:
		if rec.Code != http.StatusOK {
			t.Fatalf("first action code = %d, body = %s", rec.Code, rec.Body.String())
		}
		if !strings.Contains(rec.Body.String(), "event: task") ||
			!strings.Contains(rec.Body.String(), "event: log\ndata: finished") ||
			!strings.Contains(rec.Body.String(), "event: done\ndata: success") {
			t.Fatalf("unexpected first action body:\n%s", rec.Body.String())
		}
	case <-time.After(time.Second):
		t.Fatal("first action handler did not finish after release")
	}
}
