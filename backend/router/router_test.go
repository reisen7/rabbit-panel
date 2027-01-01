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
	"rabbit-panel/repository/sqlite"
	"rabbit-panel/router/auth"
	authsvc "rabbit-panel/service/auth"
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
