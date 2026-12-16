package auth

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"

	"rabbit-panel/config"
	"rabbit-panel/config/bootstrap"
	"rabbit-panel/middleware"
	"rabbit-panel/repository/sqlite"
)

// 端到端覆盖初始密码生命周期：
// 首次启动随机生成 → 登录返回 need_change_password → 中间件拦截其他 API
// → 改密成功 → need_change_password 解除 → secrets.env 备份被清除。
func TestInitialPasswordLifecycle(t *testing.T) {
	gin.SetMode(gin.TestMode)
	dir := t.TempDir()

	repo, err := sqlite.New(filepath.Join(dir, "auth.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { repo.Close() })

	if err := bootstrap.EnsureInitialAdmin(repo, dir); err != nil {
		t.Fatal(err)
	}

	// 初始密码应已备份到 secrets.env
	raw, err := os.ReadFile(filepath.Join(dir, "secrets.env"))
	if err != nil {
		t.Fatal(err)
	}
	var initPassword string
	for _, line := range strings.Split(string(raw), "\n") {
		if strings.HasPrefix(line, "INITIAL_ADMIN_PASSWORD=") {
			initPassword = strings.TrimPrefix(strings.TrimSpace(line), "INITIAL_ADMIN_PASSWORD=")
		}
	}
	if initPassword == "" {
		t.Fatal("initial password not found in secrets.env")
	}

	app := &config.App{
		SQLiteRepo: repo,
		JWTSecret:  []byte(strings.Repeat("t", 32)),
	}
	r := &handlers{app: app}

	engine := gin.New()
	engine.POST("/api/auth/login", r.handleLogin)

	authMW := middleware.AuthMiddleware(app.JWTSecret, "/api/auth/login")
	authed := engine.Group("/api")
	authed.Use(authMW)
	authed.POST("/auth/change-password", r.handleChangePassword)
	authed.GET("/auth/me", r.handleGetCurrentUser)

	// 直接往验证码管理器里注入已知答案，绕过 OCR
	mgr := middleware.GetCaptchaManager()
	mgr.SeedForTest("test-captcha-id", "ab12")

	login := func(password string) (int, map[string]any) {
		body, _ := json.Marshal(map[string]string{
			"username":   "admin",
			"password":   password,
			"captcha_id": "test-captcha-id",
			"captcha":    "AB12", // 不区分大小写
		})
		req := httptest.NewRequest(http.MethodPost, "/api/auth/login", strings.NewReader(string(body)))
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		engine.ServeHTTP(rec, req)
		var resp map[string]any
		_ = json.Unmarshal(rec.Body.Bytes(), &resp)
		return rec.Code, resp
	}

	// 验证码一次性消耗：登录失败会吃掉它，所以先试错误密码必须重新注入
	injectCaptcha := func() {
		mgr.SeedForTest("test-captcha-id", "ab12")
	}

	injectCaptcha()
	if code, _ := login("wrong-password"); code != http.StatusUnauthorized {
		t.Fatalf("wrong password must be rejected, got %d", code)
	}

	// 用初始密码登录成功，且 need_change_password 为 true
	injectCaptcha()
	code, resp := login(initPassword)
	if code != http.StatusOK {
		t.Fatalf("login with initial password failed: %d %v", code, resp)
	}
	if resp["need_change_password"] != true {
		t.Fatalf("need_change_password must be true, got %v", resp["need_change_password"])
	}
	token, _ := resp["token"].(string)
	if token == "" {
		t.Fatal("token missing in login response")
	}

	authedReq := func(method, path, body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", "Bearer "+token)
		rec := httptest.NewRecorder()
		engine.ServeHTTP(rec, req)
		return rec
	}

	// 改密前其他 API 被拦截为 403
	if rec := authedReq(http.MethodGet, "/api/auth/me", ""); rec.Code != http.StatusForbidden {
		t.Fatalf("need-change token must be blocked elsewhere, got %d", rec.Code)
	}

	// 旧密码错误时改密被拒
	bad, _ := json.Marshal(map[string]string{"old_password": "wrong", "new_password": "newStrongPass1"})
	if rec := authedReq(http.MethodPost, "/api/auth/change-password", string(bad)); rec.Code != http.StatusBadRequest {
		t.Fatalf("wrong old password must fail, got %d", rec.Code)
	}

	// 用初始密码作为旧密码改密成功
	good, _ := json.Marshal(map[string]string{"old_password": initPassword, "new_password": "newStrongPass1"})
	rec := authedReq(http.MethodPost, "/api/auth/change-password", string(good))
	if rec.Code != http.StatusOK {
		t.Fatalf("change password failed: %d %s", rec.Code, rec.Body.String())
	}
	var changeResp map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &changeResp)
	newToken, _ := changeResp["token"].(string)
	if newToken == "" {
		t.Fatal("new token missing after password change")
	}

	// secrets.env 中的初始密码备份必须已被清除
	raw, err = os.ReadFile(filepath.Join(dir, "secrets.env"))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), "INITIAL_ADMIN_PASSWORD") {
		t.Fatalf("initial password backup must be removed after change: %q", raw)
	}

	// 新 token 不再携带 need_change_password，其他 API 放行
	req := httptest.NewRequest(http.MethodGet, "/api/auth/me", nil)
	req.Header.Set("Authorization", "Bearer "+newToken)
	rec = httptest.NewRecorder()
	engine.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("post-change token must pass middleware, got %d", rec.Code)
	}
	var meResp map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &meResp)
	if meResp["need_change_password"] != false {
		t.Fatalf("need_change_password must be false after change, got %v", meResp["need_change_password"])
	}
}
