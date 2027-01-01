package auth

import (
	"bytes"
	"crypto/hmac"
	"crypto/sha1"
	"encoding/base32"
	"encoding/binary"
	"encoding/json"
	"fmt"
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
	"rabbit-panel/router/audit"
	authsvc "rabbit-panel/service/auth"
)

const testPassword = "initial-password-for-totp"

type totpClient struct {
	t         *testing.T
	engine    *gin.Engine
	repo      *sqlite.Store
	refreshed string
	now       time.Time
}

func newTOTPClient(t *testing.T) *totpClient {
	t.Helper()
	gin.SetMode(gin.TestMode)
	dir := t.TempDir()
	repo, err := sqlite.New(filepath.Join(dir, "auth.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { repo.Close() })
	hash, err := bcrypt.GenerateFromPassword([]byte(testPassword), bcrypt.MinCost)
	if err != nil {
		t.Fatal(err)
	}
	if err := repo.CreateUserWithFlags("admin", string(hash), false); err != nil {
		t.Fatal(err)
	}
	client := &totpClient{t: t, engine: gin.New(), repo: repo, now: time.Unix(1234567890, 0)}
	svc, err := authsvc.NewTOTPService(repo, dir, func() time.Time { return client.now })
	if err != nil {
		t.Fatal(err)
	}
	app := &config.App{SQLiteRepo: repo, AuditRepo: repo, JWTSecret: []byte(strings.Repeat("a", 32)), TOTPService: svc}
	RegisterPublic(client.engine, app)
	auth := middleware.AuthMiddlewareWithVersionCheck(app.JWTSecret, func(username string, version int64) bool {
		current, err := repo.GetTokenVersion(username)
		return err == nil && version > 0 && current == version
	})
	RegisterAccount(client.engine.Group("/api", auth, audit.Recorder(app)), app)
	return client
}

type fields = map[string]string

func (cl *totpClient) request(path, bearer string, body fields, status int) map[string]any {
	cl.t.Helper()
	method := http.MethodPost
	if body == nil {
		method = http.MethodGet
	}
	raw, err := json.Marshal(body)
	if err != nil {
		cl.t.Fatal(err)
	}
	req := httptest.NewRequest(method, "/api/auth/"+path, bytes.NewReader(raw))
	req.Header.Set("Content-Type", "application/json")
	if bearer != "" {
		req.Header.Set("Authorization", "Bearer "+bearer)
	}
	rec := httptest.NewRecorder()
	cl.engine.ServeHTTP(rec, req)
	if rec.Code != status {
		cl.t.Fatalf("%s status=%d want %d", path, rec.Code, status)
	}
	if strings.HasPrefix(path, "totp/") && rec.Header().Get("Cache-Control") != "no-store" {
		cl.t.Fatalf("%s missing no-store", path)
	}
	var result map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &result); err != nil {
		cl.t.Fatal(err)
	}
	cookies := rec.Result().Cookies()
	if status != 200 || result["totp_required"] == true {
		if len(cookies) != 0 || result["token"] != nil {
			cl.t.Fatalf("%s issued a premature session", path)
		}
	} else if path == "totp/enable" || path == "totp/disable" || path == "change-password" {
		if len(cookies) != 1 || cookies[0].Name != "token" || !cookies[0].HttpOnly || cookies[0].MaxAge != 86400 ||
			cookies[0].Value == "" || cookies[0].Value == bearer {
			cl.t.Fatalf("%s did not rotate the session cookie", path)
		}
		cl.refreshed = cookies[0].Value
		if path == "change-password" && result["token"] != cl.refreshed {
			cl.t.Fatal("password change token differs from cookie")
		}
	} else if path == "login" || path == "totp/verify-login" {
		if len(cookies) != 1 || cookies[0].Name != "token" || !cookies[0].HttpOnly || cookies[0].MaxAge != 86400 ||
			cookies[0].Value == "" || cookies[0].Value != result["token"] || result["username"] != "admin" ||
			result["need_change_password"] != false || result["message"] != "登录成功" {
			cl.t.Fatalf("%s invalid session response", path)
		}
	}
	return result
}

func (cl *totpClient) checkRotation(previous string) string {
	cl.t.Helper()
	cl.request("me", previous, nil, http.StatusUnauthorized)
	cl.request("me", cl.refreshed, nil, http.StatusOK)
	return cl.refreshed
}

func (cl *totpClient) challenge(password string) string {
	cl.t.Helper()
	res := cl.request("login", "", fields{"password": password}, 200)
	token, _ := res["challenge_token"].(string)
	if len(res) != 4 || token == "" || res["totp_required"] != true || res["username"] != "admin" || res["message"] != "请输入两步验证码" {
		cl.t.Fatal("incorrect challenge response")
	}
	return token
}

func (cl *totpClient) reject(challenge, code string, expired bool) {
	cl.t.Helper()
	res := cl.request("totp/verify-login", "", fields{"challenge_token": challenge, "code": code}, 401)
	if res["error"] != "验证码无效或已过期" || res["challenge_expired"] != expired {
		cl.t.Fatalf("unexpected challenge failure, want expired=%t", expired)
	}
}

// Simulate an authenticator independently of the service clock and code generator.
func authenticatorCode(t *testing.T, secret string, now time.Time) string {
	t.Helper()
	key, err := base32.StdEncoding.WithPadding(base32.NoPadding).DecodeString(secret)
	if err != nil {
		t.Fatal(err)
	}
	mac := hmac.New(sha1.New, key)
	binary.Write(mac, binary.BigEndian, now.Unix()/30)
	digest := mac.Sum(nil)
	offset := digest[19] & 0xf
	return fmt.Sprintf("%06d", (binary.BigEndian.Uint32(digest[offset:])&0x7fffffff)%1000000)
}

func checkRecoveryBatch(t *testing.T, res map[string]any) []string {
	t.Helper()
	values, ok := res["recovery_codes"].([]any)
	if !ok || len(values) != 8 || res["recovery_codes_remaining"] != float64(8) {
		t.Fatal("wrong batch size")
	}
	codes := make([]string, 8)
	for i, value := range values {
		code, ok := value.(string)
		if !ok || len(code) != 9 || code[4] != '-' {
			t.Fatal("bad recovery code format")
		}
		codes[i] = code
	}
	return codes
}

func TestTOTPLoginLifecycleRequiresTwoFactorsAndPreventsReplay(t *testing.T) {
	cl := newTOTPClient(t)
	login := cl.request("login", "", fields{"password": testPassword}, 200)
	if len(login) != 4 {
		t.Fatal("password-only response shape changed")
	}
	session := login["token"].(string)
	cl.request("totp/status", "", nil, 401)
	status := cl.request("totp/status", session, nil, 200)
	if status["enabled"] != false || status["recovery_codes_remaining"] != float64(0) {
		t.Fatal("unexpected initial status")
	}
	setup := cl.request("totp/setup", session, fields{}, 200)
	secret := setup["secret"].(string)
	setupToken := setup["setup_token"].(string)
	if len(secret) != 32 || setupToken == "" || !strings.Contains(setup["otpauth_uri"].(string), secret) ||
		!strings.HasPrefix(setup["qr_code"].(string), "data:image/png;base64,") {
		t.Fatal("incomplete setup response")
	}
	// Avoid ambiguous matched steps when adjacent random six-digit codes coincide.
	for authenticatorCode(t, secret, cl.now) == authenticatorCode(t, secret, cl.now.Add(-30*time.Second)) {
		cl.now = cl.now.Add(30 * time.Second)
	}
	enrollCode := authenticatorCode(t, secret, cl.now)
	enable := fields{"setup_token": setupToken, "password": "bad", "code": enrollCode}
	cl.request("totp/enable", session, enable, 400)
	enable["password"] = testPassword
	enable["code"] = "bad"
	cl.request("totp/enable", session, enable, 400)
	enable["code"] = enrollCode
	enabled := cl.request("totp/enable", session, enable, 200)
	session = cl.checkRotation(session)
	if enabled["enabled"] != true {
		t.Fatal("not enabled")
	}
	codes := checkRecoveryBatch(t, enabled)
	if cl.request("totp/setup", session, fields{}, 409)["error"] != "两步验证已启用" {
		t.Fatal("wrong conflict message")
	}
	user, err := cl.repo.GetUser("admin")
	if err != nil || user == nil || !user.TOTPEnabled || user.TOTPSecretEnc == "" || strings.Contains(user.TOTPSecretEnc, secret) ||
		len(user.TOTPRecoveryHashes) != 8 || user.TOTPLastStep != cl.now.Unix()/30 {
		t.Fatalf("invalid enrollment state: %v", err)
	}
	for _, hash := range user.TOTPRecoveryHashes {
		if cost, err := bcrypt.Cost([]byte(hash)); err != nil || cost != bcrypt.DefaultCost {
			t.Fatal("recovery code not hashed")
		}
	}

	locked := cl.challenge(testPassword)
	for attempt := 1; attempt <= 5; attempt++ {
		cl.reject(locked, "bad", attempt == 5)
	}
	challenge := cl.challenge(testPassword)
	cl.request("me", challenge, nil, 401)
	cl.reject(challenge, enrollCode, false)
	cl.now = cl.now.Add(90 * time.Second)
	loginCode := authenticatorCode(t, secret, cl.now)
	verified := cl.request("totp/verify-login", "", fields{"challenge_token": challenge, "code": loginCode}, 200)
	if verified["recovery_code_used"] != false || verified["recovery_codes_remaining"] != float64(8) {
		t.Fatal("wrong TOTP verification result")
	}
	session = verified["token"].(string)
	cl.request("me", session, nil, 200)
	cl.reject(challenge, codes[0], true)
	next := cl.challenge(testPassword)
	cl.reject(next, loginCode, false)
	recovered := cl.request("totp/verify-login", "", fields{"challenge_token": next, "code": strings.ToLower(strings.ReplaceAll(codes[0], "-", " "))}, 200)
	if recovered["recovery_code_used"] != true || recovered["recovery_codes_remaining"] != float64(7) {
		t.Fatal("recovery consumption not reported")
	}
	next = cl.challenge(testPassword)
	cl.reject(next, codes[0], false)
	status = cl.request("totp/status", session, nil, 200)
	if status["enabled"] != true || status["recovery_codes_remaining"] != float64(7) {
		t.Fatal("unexpected enabled status")
	}

	cl.request("totp/recovery-codes", session, fields{"password": testPassword, "code": codes[1]}, 400)
	cl.request("totp/recovery-codes", session, fields{"password": testPassword, "code": loginCode}, 400)
	cl.now = cl.now.Add(90 * time.Second)
	rotateCode := authenticatorCode(t, secret, cl.now)
	rotated := checkRecoveryBatch(t, cl.request("totp/recovery-codes", session, fields{"password": testPassword, "code": rotateCode}, 200))
	if rotated[0] == codes[0] {
		t.Fatal("batch unchanged")
	}
	cl.reject(next, codes[1], false)
	cl.reject(next, rotateCode, false)

	const newPassword = "changed-password-123"
	cl.request("change-password", session, fields{"old_password": testPassword, "new_password": newPassword}, 200)
	session = cl.checkRotation(session)
	cl.reject(next, rotated[0], true)
	pending := cl.challenge(newPassword)
	cl.request("totp/disable", session, fields{"password": testPassword, "code": rotated[0]}, 400)
	cl.request("totp/disable", session, fields{"password": newPassword, "code": "bad"}, 400)
	disabled := cl.request("totp/disable", session, fields{"password": newPassword, "code": rotated[0]}, 200)
	session = cl.checkRotation(session)
	if disabled["enabled"] != false || disabled["message"] != "已关闭两步验证" {
		t.Fatal("disable response mismatch")
	}
	cl.reject(pending, rotated[1], true)
	user, err = cl.repo.GetUser("admin")
	if err != nil || user == nil || user.TOTPEnabled || user.TOTPSecretEnc != "" || len(user.TOTPRecoveryHashes) != 0 || user.TOTPLastStep != 0 {
		t.Fatalf("TOTP fields not cleared: %v", err)
	}
	if res := cl.request("login", "", fields{"password": newPassword}, 200); len(res) != 4 {
		t.Fatal("password-only login not restored")
	}

	logs, err := cl.repo.ListAuditLogs(sqlite.AuditLogFilter{Resource: "auth"})
	if err != nil || len(logs) == 0 {
		t.Fatalf("audit records missing: %v", err)
	}
	sensitive := []string{testPassword, newPassword, session, secret, setupToken, challenge, next, pending, enrollCode, loginCode, rotateCode}
	sensitive = append(sensitive, codes...)
	sensitive = append(sensitive, rotated...)
	for _, log := range logs {
		metadata := strings.Join([]string{log.Actor, log.Action, log.Source, log.Target, log.Resource, log.Detail, log.Status, log.NodeID}, " ")
		for _, value := range sensitive {
			if strings.Contains(metadata, value) {
				t.Fatal("secret in audit metadata")
			}
		}
	}
}

func TestTOTPVerifyLoginRejectsMissingChallengesAndRateLimitsAtFifteen(t *testing.T) {
	cl := newTOTPClient(t)
	for range 15 {
		cl.reject("missing", "bad", true)
	}
	cl.request("totp/verify-login", "", fields{}, http.StatusTooManyRequests)
}
