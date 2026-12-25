package compose

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/docker/docker/api/types"
	"github.com/gin-gonic/gin"

	"rabbit-panel/middleware"
	dockerrepo "rabbit-panel/repository/docker"
	filerepo "rabbit-panel/repository/file"
	"rabbit-panel/service/compose"
)

type emptyDocker struct{ dockerrepo.Repository }

func (*emptyDocker) ContainerList(context.Context, types.ContainerListOptions) ([]types.Container, error) {
	return nil, nil
}

var composeTestJWT = []byte("0123456789abcdef0123456789abcdef")

// newComposeTestEngine 用真实 filerepo.Store（t.TempDir 隔离 ./compose_projects）
// 与 stub docker 仓库组装 compose 路由，和线上一样走用户 JWT 认证。
func newComposeTestEngine(t *testing.T) *gin.Engine {
	t.Helper()
	gin.SetMode(gin.TestMode)
	t.Chdir(t.TempDir())
	engine := gin.New()
	api := engine.Group("/api")
	api.Use(middleware.AuthMiddleware(composeTestJWT, "/api/auth/login", "/api/health"))
	Register(api, compose.New(&emptyDocker{}, filerepo.New()))
	return engine
}

func composeAuthRequest(t *testing.T, method, path string, body any) *http.Request {
	t.Helper()
	var reader *bytes.Reader
	if body != nil {
		data, err := json.Marshal(body)
		if err != nil {
			t.Fatalf("marshal body: %v", err)
		}
		reader = bytes.NewReader(data)
	} else {
		reader = bytes.NewReader(nil)
	}
	req := httptest.NewRequest(method, path, reader)
	req.Header.Set("Content-Type", "application/json")
	token, err := middleware.GenerateToken("admin", false, composeTestJWT)
	if err != nil {
		t.Fatalf("GenerateToken: %v", err)
	}
	req.Header.Set("Authorization", "Bearer "+token)
	return req
}

// 恶意项目名必须在进入 service 之前被 400 拒绝（而非 500/SSE 流内错误），
// 错误信息含"项目名"便于前端展示与排查。
func TestComposeEndpointsRejectTraversalProjectName(t *testing.T) {
	engine := newComposeTestEngine(t)

	cases := []struct {
		name   string
		method string
		path   string
		body   any
	}{
		{"create", http.MethodPost, "/api/compose/create", map[string]any{"name": "../x", "content": "x"}},
		{"file GET query", http.MethodGet, "/api/compose/file?project=..%2fx", nil},
		{"file POST body", http.MethodPost, "/api/compose/file", map[string]any{"project": "../x", "content": "x"}},
		{"file POST query", http.MethodPost, "/api/compose/file?project=..%2fx", map[string]any{"content": "x"}},
		{"save POST body", http.MethodPost, "/api/compose/save", map[string]any{"project": "../x", "content": "x"}},
		{"action", http.MethodPost, "/api/compose/action", map[string]any{"project": "../x", "action": "up"}},
		{"delete", http.MethodPost, "/api/compose/delete", map[string]any{"project": "../x"}},
		{"status", http.MethodGet, "/api/compose/status?project=..%2fx", nil},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			rec := httptest.NewRecorder()
			engine.ServeHTTP(rec, composeAuthRequest(t, tc.method, tc.path, tc.body))
			if rec.Code != http.StatusBadRequest {
				t.Fatalf("code = %d, want 400; body = %s", rec.Code, rec.Body.String())
			}
			if !strings.Contains(rec.Body.String(), "项目名") {
				t.Fatalf("body 应含项目名校验错误, got %s", rec.Body.String())
			}
			// action 端点在拒绝时必须是普通 JSON，不得已进入 SSE 流
			if tc.name == "action" {
				if ct := rec.Header().Get("Content-Type"); strings.Contains(ct, "event-stream") {
					t.Fatalf("action 拒绝时不得使用 SSE 响应, content-type = %s", ct)
				}
			}
		})
	}
}

// 合法项目名必须能通过校验：create/file/status/delete 走通完整流程，
// action 至少不返回 400（docker 二进制在测试机未必可用，错误进 SSE 流属预期）。
func TestComposeEndpointsAcceptValidProjectName(t *testing.T) {
	engine := newComposeTestEngine(t)

	rec := httptest.NewRecorder()
	engine.ServeHTTP(rec, composeAuthRequest(t, http.MethodPost, "/api/compose/create",
		map[string]any{"name": "valid-proj", "content": "services: {}\n"}))
	if rec.Code != http.StatusOK {
		t.Fatalf("create code = %d, body = %s", rec.Code, rec.Body.String())
	}

	rec = httptest.NewRecorder()
	engine.ServeHTTP(rec, composeAuthRequest(t, http.MethodGet, "/api/compose/file?project=valid-proj", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("file GET code = %d, body = %s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), "services") {
		t.Fatalf("file content unexpected: %s", rec.Body.String())
	}

	rec = httptest.NewRecorder()
	engine.ServeHTTP(rec, composeAuthRequest(t, http.MethodGet, "/api/compose/status?project=valid-proj", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("status code = %d, body = %s", rec.Code, rec.Body.String())
	}

	// 未知 action 必须在写 SSE 响应头之前返回 400 JSON，
	// 且错误来自 action 校验而不是项目名校验。
	rec = httptest.NewRecorder()
	engine.ServeHTTP(rec, composeAuthRequest(t, http.MethodPost, "/api/compose/action",
		map[string]any{"project": "valid-proj", "action": "bogus"}))
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("unknown action code = %d, want 400; body = %s", rec.Code, rec.Body.String())
	}
	if ct := rec.Header().Get("Content-Type"); strings.Contains(ct, "event-stream") {
		t.Fatalf("invalid action must not use SSE, content-type = %s", ct)
	}
	if !strings.Contains(rec.Body.String(), compose.ErrInvalidAction.Error()) {
		t.Fatalf("invalid action body = %s", rec.Body.String())
	}

	rec = httptest.NewRecorder()
	engine.ServeHTTP(rec, composeAuthRequest(t, http.MethodPost, "/api/compose/delete",
		map[string]any{"project": "valid-proj"}))
	if rec.Code != http.StatusOK {
		t.Fatalf("delete code = %d, body = %s", rec.Code, rec.Body.String())
	}
}

func TestComposeCreateExclusiveEndpointCreatesOnceAndConflicts(t *testing.T) {
	engine := newComposeTestEngine(t)
	const content = "services:\n  web:\n    image: nginx\n"

	rec := httptest.NewRecorder()
	engine.ServeHTTP(rec, composeAuthRequest(t, http.MethodPost, "/api/compose/create-exclusive",
		map[string]any{"name": "exclusive-proj", "content": content}))
	if rec.Code != http.StatusOK {
		t.Fatalf("create-exclusive code = %d, body = %s", rec.Code, rec.Body.String())
	}
	var created struct {
		Status  string `json:"status"`
		Created bool   `json:"created"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &created); err != nil {
		t.Fatalf("decode created response: %v (%s)", err, rec.Body.String())
	}
	if created.Status != "success" || !created.Created {
		t.Fatalf("created response = %+v, want status=success created=true", created)
	}

	rec = httptest.NewRecorder()
	engine.ServeHTTP(rec, composeAuthRequest(t, http.MethodGet, "/api/compose/file?project=exclusive-proj", nil))
	if rec.Code != http.StatusOK || rec.Body.String() != content {
		t.Fatalf("file GET code = %d, body = %q", rec.Code, rec.Body.String())
	}

	rec = httptest.NewRecorder()
	engine.ServeHTTP(rec, composeAuthRequest(t, http.MethodPost, "/api/compose/create-exclusive",
		map[string]any{"name": "exclusive-proj", "content": "services: {}\n"}))
	if rec.Code != http.StatusConflict {
		t.Fatalf("duplicate create-exclusive code = %d, want 409; body = %s", rec.Code, rec.Body.String())
	}
	var conflict struct {
		Code  string `json:"code"`
		Error string `json:"error"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &conflict); err != nil {
		t.Fatalf("decode conflict response: %v (%s)", err, rec.Body.String())
	}
	if conflict.Code != "compose_project_exists" {
		t.Fatalf("conflict code = %q, want compose_project_exists", conflict.Code)
	}
	if conflict.Error == "" {
		t.Fatal("conflict response missing error message")
	}

	rec = httptest.NewRecorder()
	engine.ServeHTTP(rec, composeAuthRequest(t, http.MethodGet, "/api/compose/file?project=exclusive-proj", nil))
	if rec.Code != http.StatusOK || rec.Body.String() != content {
		t.Fatalf("conflict overwrote content: code = %d, body = %q", rec.Code, rec.Body.String())
	}

	for _, name := range []string{"", "../escape", "nested/name", " leading"} {
		rec = httptest.NewRecorder()
		engine.ServeHTTP(rec, composeAuthRequest(t, http.MethodPost, "/api/compose/create-exclusive",
			map[string]any{"name": name, "content": "services: {}\n"}))
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("invalid name %q code = %d, want 400; body = %s", name, rec.Code, rec.Body.String())
		}
	}
}
