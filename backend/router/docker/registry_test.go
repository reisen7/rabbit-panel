package docker

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"

	"rabbit-panel/config"
	filerepo "rabbit-panel/repository/file"
	dockerservice "rabbit-panel/service/docker"
)

func newRegistryRoutesForTest(t *testing.T) (*gin.Engine, string) {
	t.Helper()
	dir := t.TempDir()
	t.Chdir(dir)
	t.Setenv("DOCKER_CONFIG", filepath.Join(dir, "docker"))
	t.Setenv("HOME", dir)
	t.Setenv("USERPROFILE", dir)
	app := &config.App{RegistryService: dockerservice.NewRegistryService(filerepo.New())}
	gin.SetMode(gin.TestMode)
	engine := gin.New()
	RegisterRegistries(engine.Group("/api"), app)
	return engine, dir
}

func requestRegistryEndpoint(engine *gin.Engine, method, target, body string) *httptest.ResponseRecorder {
	var reader *strings.Reader
	if body != "" {
		reader = strings.NewReader(body)
	}
	var req *http.Request
	if reader != nil {
		req = httptest.NewRequest(method, target, reader)
	} else {
		req = httptest.NewRequest(method, target, nil)
	}
	if method == http.MethodPost {
		req.Header.Set("Content-Type", "application/json")
	}
	rec := httptest.NewRecorder()
	engine.ServeHTTP(rec, req)
	return rec
}

func TestRegistryHandlersManageRegistryLifecycleWithoutExposingPasswords(t *testing.T) {
	engine, dir := newRegistryRoutesForTest(t)

	rec := requestRegistryEndpoint(engine, http.MethodGet, "/api/registries", "")
	if rec.Code != http.StatusOK || strings.TrimSpace(rec.Body.String()) != "[]" {
		t.Fatalf("empty list status = %d; body = %s", rec.Code, rec.Body)
	}

	for _, body := range []string{"", "{", "[]", `{"name":123}`} {
		rec := requestRegistryEndpoint(engine, http.MethodPost, "/api/registries/create", body)
		if rec.Code != http.StatusBadRequest {
			t.Errorf("create body %q: status = %d; want 400", body, rec.Code)
		}
	}
	for _, body := range []string{"", "{", "[]", `{"url":123}`} {
		rec := requestRegistryEndpoint(engine, http.MethodPost, "/api/registries/remove", body)
		if rec.Code != http.StatusBadRequest {
			t.Errorf("remove body %q: status = %d; want 400", body, rec.Code)
		}
	}

	rec = requestRegistryEndpoint(engine, http.MethodPost, "/api/registries/create",
		`{"name":"Private","url":"https://registry.example.com","username":"alice","password":"secret"}`)
	if rec.Code != http.StatusOK || rec.Body.String() != `{"status":"success"}` {
		t.Fatalf("create status = %d; body = %s", rec.Code, rec.Body)
	}

	rec = requestRegistryEndpoint(engine, http.MethodGet, "/api/registries", "")
	var list []map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &list); err != nil || rec.Code != http.StatusOK || len(list) != 1 {
		t.Fatalf("list status = %d; body = %s; err = %v", rec.Code, rec.Body, err)
	}
	item := list[0]
	if item["name"] != "Private" || item["url"] != "https://registry.example.com" || item["username"] != "alice" {
		t.Fatalf("unexpected registry item: %v", item)
	}
	if _, exists := item["password"]; exists || strings.Contains(rec.Body.String(), "secret") {
		t.Fatalf("registry list exposed password: %s", rec.Body)
	}
	if item["id"] == "" || item["createdAt"] == "" || item["updatedAt"] == "" {
		t.Fatalf("registry metadata missing: %v", item)
	}

	raw, err := os.ReadFile(filepath.Join(dir, "data", "registries.json"))
	if err != nil || !strings.Contains(string(raw), "secret") {
		t.Fatalf("password was not persisted: err=%v data=%s", err, raw)
	}

	rec = requestRegistryEndpoint(engine, http.MethodPost, "/api/registries/create",
		`{"name":"Moved","url":"https://new.example.com","previous_url":"https://registry.example.com"}`)
	if rec.Code != http.StatusOK || rec.Body.String() != `{"status":"success"}` {
		t.Fatalf("rename status = %d; body = %s", rec.Code, rec.Body)
	}
	rec = requestRegistryEndpoint(engine, http.MethodGet, "/api/registries", "")
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"url":"https://new.example.com"`) ||
		strings.Contains(rec.Body.String(), "registry.example.com") {
		t.Fatalf("rename did not replace previous url: %s", rec.Body)
	}
	raw, err = os.ReadFile(filepath.Join(dir, "data", "registries.json"))
	if err != nil || !strings.Contains(string(raw), "secret") || strings.Contains(string(raw), "registry.example.com") {
		t.Fatalf("rename lost password or kept old record: err=%v data=%s", err, raw)
	}

	rec = requestRegistryEndpoint(engine, http.MethodPost, "/api/registries/remove", `{"url":"https://new.example.com"}`)
	if rec.Code != http.StatusOK || rec.Body.String() != `{"status":"success"}` {
		t.Fatalf("remove status = %d; body = %s", rec.Code, rec.Body)
	}
	rec = requestRegistryEndpoint(engine, http.MethodGet, "/api/registries", "")
	if rec.Code != http.StatusOK || strings.TrimSpace(rec.Body.String()) != "[]" {
		t.Fatalf("list after remove status = %d; body = %s", rec.Code, rec.Body)
	}
}

func TestRegistryHandlersPropagateRepositoryErrors(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir)
	t.Setenv("DOCKER_CONFIG", filepath.Join(dir, "docker"))
	if err := os.MkdirAll(filepath.Join(dir, "data"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "data", "registries.json"), []byte("{broken"), 0600); err != nil {
		t.Fatal(err)
	}
	app := &config.App{RegistryService: dockerservice.NewRegistryService(filerepo.New())}
	gin.SetMode(gin.TestMode)
	engine := gin.New()
	RegisterRegistries(engine.Group("/api"), app)

	for _, tc := range []struct {
		name   string
		method string
		target string
		body   string
	}{
		{name: "list", method: http.MethodGet, target: "/api/registries"},
		{name: "create", method: http.MethodPost, target: "/api/registries/create", body: `{"name":"x","url":"https://x.example.com"}`},
		{name: "remove", method: http.MethodPost, target: "/api/registries/remove", body: `{"url":"https://x.example.com"}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rec := requestRegistryEndpoint(engine, tc.method, tc.target, tc.body)
			if rec.Code != http.StatusInternalServerError || !strings.Contains(rec.Body.String(), "error") {
				t.Fatalf("status = %d; body = %s", rec.Code, rec.Body)
			}
		})
	}
}

func TestRegistryTestHandlerRejectsInvalidPayloads(t *testing.T) {
	engine, _ := newRegistryRoutesForTest(t)
	for _, body := range []string{"", "{", "[]", `{"url":123}`} {
		rec := requestRegistryEndpoint(engine, http.MethodPost, "/api/registries/test", body)
		if rec.Code != http.StatusBadRequest {
			t.Errorf("body %q: status = %d; want 400", body, rec.Code)
		}
	}
}

func TestRegistryTestHandlerReportsConnectionOutcomes(t *testing.T) {
	for _, tc := range []struct {
		name        string
		server      http.HandlerFunc
		body        func(url string) string
		wantSuccess bool
		wantMessage string
	}{
		{
			name: "public registry reachable",
			server: func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(http.StatusOK)
			},
			body:        func(url string) string { return fmt.Sprintf(`{"url":%q}`, url) },
			wantSuccess: true,
			wantMessage: "连接成功",
		},
		{
			name: "authenticated registry accepts credentials",
			server: func(w http.ResponseWriter, r *http.Request) {
				user, pass, ok := r.BasicAuth()
				if r.URL.Path == "/v2/" && ok && user == "alice" && pass == "secret" {
					w.WriteHeader(http.StatusOK)
					return
				}
				w.WriteHeader(http.StatusUnauthorized)
			},
			body: func(url string) string {
				return fmt.Sprintf(`{"url":%q,"username":"alice","password":"secret"}`, url)
			},
			wantSuccess: true,
			wantMessage: "认证成功",
		},
		{
			name: "registry requires login",
			server: func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(http.StatusUnauthorized)
			},
			body:        func(url string) string { return fmt.Sprintf(`{"url":%q}`, url) },
			wantSuccess: false,
			wantMessage: "仓库需要登录",
		},
		{
			name: "wrong credentials rejected",
			server: func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("WWW-Authenticate", `Basic realm="test"`)
				w.WriteHeader(http.StatusUnauthorized)
			},
			body: func(url string) string {
				return fmt.Sprintf(`{"url":%q,"username":"alice","password":"wrong"}`, url)
			},
			wantSuccess: false,
			wantMessage: "用户名或密码错误",
		},
		{
			name: "endpoint failure reports generic failure",
			server: func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(http.StatusNotFound)
			},
			body:        func(url string) string { return fmt.Sprintf(`{"url":%q}`, url) },
			wantSuccess: false,
			wantMessage: "连接失败，请检查地址和凭据",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			server := httptest.NewServer(tc.server)
			t.Cleanup(server.Close)
			engine, _ := newRegistryRoutesForTest(t)
			rec := requestRegistryEndpoint(engine, http.MethodPost, "/api/registries/test", tc.body(server.URL))
			if rec.Code != http.StatusOK {
				t.Fatalf("status = %d; body = %s", rec.Code, rec.Body)
			}
			var result struct {
				Success bool   `json:"success"`
				Message string `json:"message"`
			}
			if err := json.Unmarshal(rec.Body.Bytes(), &result); err != nil {
				t.Fatal(err)
			}
			if result.Success != tc.wantSuccess || result.Message != tc.wantMessage {
				t.Fatalf("result = %+v; want success=%v message=%q", result, tc.wantSuccess, tc.wantMessage)
			}
		})
	}
}

func TestRegistryTestHandlerUsesStoredCredentialsWhenPasswordOmitted(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		user, pass, ok := r.BasicAuth()
		if r.URL.Path == "/v2/" && ok && user == "alice" && pass == "secret" {
			w.WriteHeader(http.StatusOK)
			return
		}
		w.WriteHeader(http.StatusUnauthorized)
	}))
	t.Cleanup(server.Close)

	engine, _ := newRegistryRoutesForTest(t)
	createBody := fmt.Sprintf(`{"name":"Local","url":%q,"username":"alice","password":"secret"}`, server.URL)
	rec := requestRegistryEndpoint(engine, http.MethodPost, "/api/registries/create", createBody)
	if rec.Code != http.StatusOK {
		t.Fatalf("create status = %d; body = %s", rec.Code, rec.Body)
	}
	testBody := fmt.Sprintf(`{"url":%q}`, server.URL)
	rec = requestRegistryEndpoint(engine, http.MethodPost, "/api/registries/test", testBody)
	if rec.Code != http.StatusOK {
		t.Fatalf("test status = %d; body = %s", rec.Code, rec.Body)
	}
	var result struct {
		Success bool   `json:"success"`
		Message string `json:"message"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &result); err != nil {
		t.Fatal(err)
	}
	if !result.Success || result.Message != "认证成功" {
		t.Fatalf("stored credentials not used: %+v", result)
	}
}
