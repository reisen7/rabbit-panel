package router

import (
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"golang.org/x/crypto/bcrypt"

	"rabbit-panel/config"
	"rabbit-panel/middleware"
	"rabbit-panel/repository/sqlite"
	"rabbit-panel/router/auth"
	authsvc "rabbit-panel/service/auth"
	nodes "rabbit-panel/service/node"
)

func TestWorkerRejectsPanelAuthWithLocalAdmin(t *testing.T) {
	gin.SetMode(gin.TestMode)
	dir := t.TempDir()
	repo, err := sqlite.New(filepath.Join(dir, "auth.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { repo.Close() })
	hash, err := bcrypt.GenerateFromPassword([]byte("local-password"), bcrypt.MinCost)
	if err != nil {
		t.Fatal(err)
	}
	if err := repo.CreateUserWithFlags("admin", string(hash), false); err != nil {
		t.Fatal(err)
	}
	svc, err := authsvc.NewTOTPService(repo, dir, time.Now)
	if err != nil {
		t.Fatal(err)
	}
	app := &config.App{
		Mode: "worker", Engine: gin.New(), SQLiteRepo: repo, TOTPService: svc,
		JWTSecret: []byte(strings.Repeat("a", 32)), NodeSecret: strings.Repeat("b", 32),
	}
	NewRouter(app).Register()
	for _, route := range app.Engine.Routes() {
		if strings.HasPrefix(route.Path, "/api/auth/") {
			t.Errorf("worker registered %s %s", route.Method, route.Path)
		}
	}

	assertRejected := func(engine *gin.Engine, method, path string, want int) {
		t.Helper()
		req := httptest.NewRequest(method, path, strings.NewReader(`{"username":"admin","password":"local-password"}`))
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		engine.ServeHTTP(rec, req)
		if rec.Code != want || rec.Header().Get("Set-Cookie") != "" || strings.Contains(rec.Body.String(), `"token"`) {
			t.Errorf("%s: status=%d, want %d without session", path, rec.Code, want)
		}
		if want == http.StatusForbidden && !strings.Contains(rec.Body.String(), "Worker 节点不提供面板登录或账户管理") {
			t.Errorf("%s: missing worker rejection", path)
		}
	}
	assertRejected(app.Engine, http.MethodPost, "/api/auth/login", http.StatusNotFound)

	// Even if the panel routes are wired directly, valid local credentials must not work.
	direct := gin.New()
	auth.RegisterPublic(direct, app)
	auth.RegisterAccount(direct.Group("/api"), app)
	for _, route := range direct.Routes() {
		assertRejected(direct, route.Method, route.Path, http.StatusForbidden)
	}
}

func TestMasterRejectsRevokedSessionsBeforeLocalHandlersAndProxy(t *testing.T) {
	gin.SetMode(gin.TestMode)
	repo, err := sqlite.New(filepath.Join(t.TempDir(), "auth.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { repo.Close() })
	if err := repo.CreateUserWithFlags("admin", "unused", false); err != nil {
		t.Fatal(err)
	}
	app := &config.App{
		Mode: "master", Engine: gin.New(), SQLiteRepo: repo, JWTSecret: []byte(strings.Repeat("a", 32)),
		NodeSecret: strings.Repeat("b", 32),
	}
	app.NodeService = &nodes.Service{}
	NewRouter(app).Register()

	request := func(method, path, token string, want int) *httptest.ResponseRecorder {
		t.Helper()
		req := httptest.NewRequest(method, path, nil)
		if token != "" {
			req.AddCookie(&http.Cookie{Name: "token", Value: token})
		}
		rec := httptest.NewRecorder()
		app.Engine.ServeHTTP(rec, req)
		if rec.Code != want || rec.Result().Header.Get("X-Frame-Options") != "DENY" {
			t.Fatalf("%s %s: status = %d, want %d with security headers", method, req.URL.Path, rec.Code, want)
		}
		return rec
	}
	sign := func(username string, version int64) string {
		t.Helper()
		token, err := middleware.GenerateTokenWithVersion(username, false, version, app.JWTSecret)
		if err != nil {
			t.Fatal(err)
		}
		return token
	}
	const me = "/api/auth/me"
	const proxy = "/api/containers?target_node=missing&token="
	request("GET", "/assets/missing.js", "", 404)
	request("GET", me, sign("missing", 1), 401)
	legacy, err := middleware.GenerateToken("admin", false, app.JWTSecret)
	if err != nil {
		t.Fatal(err)
	}
	request("GET", me, legacy, 401)
	request("GET", proxy+legacy, "", 401)
	current := sign("admin", 1)
	request("GET", me, current, 200)
	request("GET", proxy+current, "", 409) // Authenticated; unknown node.
	logout := request("POST", "/api/auth/logout", current, 200)
	cookies := logout.Result().Cookies()
	if len(cookies) != 1 || cookies[0].Name != "token" || cookies[0].MaxAge >= 0 || cookies[0].Value != "" {
		t.Fatal("logout did not clear the cookie")
	}
	request("GET", me, current, 401)
	request("GET", proxy+current, "", 401)
	request("POST", "/api/auth/logout", current, 401)
	next := sign("admin", 2)
	request("GET", me, next, 200)
	if err := repo.Close(); err != nil {
		t.Fatal(err)
	}
	request("GET", me, next, 401)
	request("GET", proxy+next, "", 401)
}
