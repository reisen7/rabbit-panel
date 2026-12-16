package auth

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"
	"time"

	"github.com/gin-gonic/gin"

	"rabbit-panel/config"
	"rabbit-panel/middleware"
	"rabbit-panel/repository/sqlite"
)

func TestLoginRequiresCaptchaAfterThreeFailuresAndResetsOnSuccess(t *testing.T) {
	gin.SetMode(gin.TestMode)
	repo, err := sqlite.New(filepath.Join(t.TempDir(), "login.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { repo.Close() })
	const password = "test-password"
	if err := repo.CreateUser("admin", password); err != nil {
		t.Fatal(err)
	}
	handler := handlers{app: &config.App{SQLiteRepo: repo, JWTSecret: bytes.Repeat([]byte{'k'}, 32)}}
	engine := gin.New()
	engine.POST("/login", handler.handleLogin)

	login := func(client, password, code string, wantStatus int, wantChallenge bool) {
		t.Helper()
		fields := map[string]string{"password": password}
		if code != "" {
			fields["captcha_id"] = "login-test"
			fields["captcha"] = code
		}
		body, err := json.Marshal(fields)
		if err != nil {
			t.Fatal(err)
		}
		req := httptest.NewRequest(http.MethodPost, "/login", bytes.NewReader(body))
		req.RemoteAddr = client
		rec := httptest.NewRecorder()
		engine.ServeHTTP(rec, req)
		var result map[string]any
		if err := json.Unmarshal(rec.Body.Bytes(), &result); err != nil {
			t.Fatal(err)
		}
		if rec.Code != wantStatus || (result["captcha_required"] == true) != wantChallenge {
			t.Fatalf("status=%d captcha_required=%v, want %d %t", rec.Code, result["captcha_required"], wantStatus, wantChallenge)
		}
		if (rec.Header().Get("Set-Cookie") != "") != (wantStatus == http.StatusOK) {
			t.Fatal("session cookie must only be set on success")
		}
	}

	const client = "192.0.2.1:5010"
	login(client, "wrong", "", http.StatusUnauthorized, false)
	login(client, "wrong", "", http.StatusUnauthorized, false)
	login(client, "wrong", "", http.StatusUnauthorized, true)
	login("192.0.2.2:5010", password, "", http.StatusOK, false)
	login("192.0.2.1:5020", password, "", http.StatusBadRequest, true)
	mgr := middleware.GetCaptchaManager()
	mgr.SeedForTest("login-test", "AB12")
	login(client, password, "bad", http.StatusBadRequest, true)
	login(client, password, "AB12", http.StatusBadRequest, true)
	mgr.SeedForTest("login-test", "AB12")
	login(client, "wrong", "AB12", http.StatusUnauthorized, true)
	mgr.SeedForTest("login-test", "AB12")
	login(client, password, "AB12", http.StatusOK, false)
	login(client, password, "", http.StatusOK, false)
}

func TestBusyLoginIsRejectedAndInactiveFailuresExpire(t *testing.T) {
	var attempts loginAttempts
	now := time.Unix(0, 0)
	const ip = "192.0.2.1"
	client := attempts.begin(ip, now)
	for range captchaThreshold {
		client.recordFailure(now)
	}
	if attempts.begin(ip, now.Add(time.Minute)) != nil {
		t.Fatal("second password check started before the first completed")
	}
	attempts.finish(ip)
	if !attempts.begin(ip, now.Add(loginFailureTTL-time.Second)).needsCaptcha() {
		t.Fatal("challenge expired too early")
	}
	attempts.finish(ip)
	if attempts.begin(ip, now.Add(loginFailureTTL)).needsCaptcha() {
		t.Fatal("expired failures should not require a captcha")
	}
	attempts.finish(ip)
	if len(attempts.clients) != 0 {
		t.Fatal("idle client retained after expiration")
	}
}
