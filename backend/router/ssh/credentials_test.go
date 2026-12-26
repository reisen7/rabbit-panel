package ssh

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"

	"rabbit-panel/config"
	"rabbit-panel/repository/sqlite"
	sshservice "rabbit-panel/service/ssh"
)

type sshTestEnv struct {
	engine *gin.Engine
	repo   *sqlite.Store
	svc    *sshservice.Service
}

func newSshTestEnv(t *testing.T) *sshTestEnv {
	t.Helper()
	dir := t.TempDir()
	repo, err := sqlite.New(filepath.Join(dir, "auth.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = repo.Close() })
	svc, err := sshservice.New(repo, dir)
	if err != nil {
		t.Fatal(err)
	}
	gin.SetMode(gin.TestMode)
	engine := gin.New()
	Register(engine.Group("/api"), &config.App{SshService: svc})
	return &sshTestEnv{engine: engine, repo: repo, svc: svc}
}

type failingSshRepository struct{ err error }

func (f failingSshRepository) ListSshCredentials(string) ([]*sqlite.SshCredentialRecord, error) {
	return nil, f.err
}

func (f failingSshRepository) GetSshCredential(int64) (*sqlite.SshCredentialRecord, error) {
	return nil, f.err
}

func (f failingSshRepository) CreateSshCredential(*sqlite.SshCredentialRecord) (int64, error) {
	return 0, f.err
}

func (f failingSshRepository) UpdateSshCredentialPassword(int64, string) error {
	return f.err
}

func (f failingSshRepository) DeleteSshCredential(int64) error {
	return f.err
}

func (f failingSshRepository) GetSshHostKey(string, int) (*sqlite.SshHostKeyRecord, error) {
	return nil, f.err
}

func (f failingSshRepository) UpsertSshHostKey(*sqlite.SshHostKeyRecord) error {
	return f.err
}

func (f failingSshRepository) DeleteSshHostKey(string, int) error {
	return f.err
}

func (f failingSshRepository) ListSshHostKeys() ([]*sqlite.SshHostKeyRecord, error) {
	return nil, f.err
}

func newFailingSshTestEngine(t *testing.T, repoErr error) *gin.Engine {
	t.Helper()
	svc, err := sshservice.New(failingSshRepository{err: repoErr}, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	gin.SetMode(gin.TestMode)
	engine := gin.New()
	Register(engine.Group("/api"), &config.App{SshService: svc})
	return engine
}

func requestSshEndpoint(engine *gin.Engine, method, target, body string) *httptest.ResponseRecorder {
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

func TestSshCredentialRoutesValidateCreateListUpsertAndDelete(t *testing.T) {
	env := newSshTestEnv(t)

	rec := requestSshEndpoint(env.engine, http.MethodGet, "/api/ssh/credentials", "")
	if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "node_id 不能为空") {
		t.Fatalf("missing node_id status = %d; body = %s", rec.Code, rec.Body)
	}
	rec = requestSshEndpoint(env.engine, http.MethodGet, "/api/ssh/credentials?node_id=node-1", "")
	if rec.Code != http.StatusOK || strings.TrimSpace(rec.Body.String()) != "[]" {
		t.Fatalf("empty list status = %d; body = %s", rec.Code, rec.Body)
	}

	for _, body := range []string{
		"",
		"{",
		"[]",
		`{}`,
		`{"host":"10.0.0.5","username":"root","password":"pw"}`,
		`{"node_id":"node-1","username":"root","password":"pw"}`,
		`{"node_id":"node-1","host":"10.0.0.5","password":"pw"}`,
		`{"node_id":"node-1","host":"10.0.0.5","username":"root"}`,
	} {
		rec := requestSshEndpoint(env.engine, http.MethodPost, "/api/ssh/credentials", body)
		if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "参数不完整") {
			t.Errorf("create body %q: status = %d; body = %s", body, rec.Code, rec.Body)
		}
	}

	rec = requestSshEndpoint(env.engine, http.MethodPost, "/api/ssh/credentials",
		`{"node_id":"node-1","host":"  10.0.0.5  ","port":0,"username":"root","password":"first-password"}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("first create status = %d; body = %s", rec.Code, rec.Body)
	}
	var first sqlite.SshCredentialRecord
	if err := json.Unmarshal(rec.Body.Bytes(), &first); err != nil {
		t.Fatal(err)
	}
	if first.ID <= 0 || first.NodeID != "node-1" || first.Host != "10.0.0.5" || first.Port != 22 || first.Username != "root" {
		t.Fatalf("unexpected created credential: %+v", first)
	}
	if strings.Contains(rec.Body.String(), "first-password") || strings.Contains(rec.Body.String(), "password_enc") {
		t.Fatalf("create response exposed password: %s", rec.Body)
	}

	rec = requestSshEndpoint(env.engine, http.MethodPost, "/api/ssh/credentials",
		`{"node_id":"node-1","host":"10.0.0.6","port":70000,"username":"root","password":"pw2"}`)
	var outOfRange sqlite.SshCredentialRecord
	if err := json.Unmarshal(rec.Body.Bytes(), &outOfRange); err != nil || rec.Code != http.StatusOK || outOfRange.Port != 22 {
		t.Fatalf("out-of-range port status = %d; body = %s; err = %v", rec.Code, rec.Body, err)
	}

	rec = requestSshEndpoint(env.engine, http.MethodPost, "/api/ssh/credentials",
		`{"node_id":"node-1","host":"10.0.0.7","port":2222,"username":"root","password":"pw3"}`)
	var explicit sqlite.SshCredentialRecord
	if err := json.Unmarshal(rec.Body.Bytes(), &explicit); err != nil || rec.Code != http.StatusOK || explicit.Port != 2222 {
		t.Fatalf("explicit port status = %d; body = %s; err = %v", rec.Code, rec.Body, err)
	}

	rec = requestSshEndpoint(env.engine, http.MethodPost, "/api/ssh/credentials",
		`{"node_id":"node-1","host":"10.0.0.5","port":22,"username":"root","password":"second-password"}`)
	var updated sqlite.SshCredentialRecord
	if err := json.Unmarshal(rec.Body.Bytes(), &updated); err != nil || rec.Code != http.StatusOK {
		t.Fatalf("upsert status = %d; body = %s; err = %v", rec.Code, rec.Body, err)
	}
	if updated.ID != first.ID {
		t.Fatalf("upsert changed id: got %d want %d", updated.ID, first.ID)
	}
	_, plain, err := env.svc.CredentialForConnect(first.ID)
	if err != nil || plain != "second-password" {
		t.Fatalf("upsert did not update password: plain=%q err=%v", plain, err)
	}

	rec = requestSshEndpoint(env.engine, http.MethodGet, "/api/ssh/credentials?node_id=node-1", "")
	if rec.Code != http.StatusOK || strings.Contains(rec.Body.String(), "second-password") {
		t.Fatalf("list status = %d; body = %s", rec.Code, rec.Body)
	}
	var list []sqlite.SshCredentialRecord
	if err := json.Unmarshal(rec.Body.Bytes(), &list); err != nil || len(list) != 3 {
		t.Fatalf("list len = %d; err = %v; body = %s", len(list), err, rec.Body)
	}
	rec = requestSshEndpoint(env.engine, http.MethodGet, "/api/ssh/credentials?node_id=node-2", "")
	if rec.Code != http.StatusOK || strings.TrimSpace(rec.Body.String()) != "[]" {
		t.Fatalf("other node list status = %d; body = %s", rec.Code, rec.Body)
	}

	for _, target := range []string{
		"/api/ssh/credentials",
		"/api/ssh/credentials?id=",
		"/api/ssh/credentials?id=abc",
		"/api/ssh/credentials?id=0",
		"/api/ssh/credentials?id=-5",
	} {
		rec := requestSshEndpoint(env.engine, http.MethodDelete, target, "")
		if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "id 无效") {
			t.Errorf("delete %q: status = %d; body = %s", target, rec.Code, rec.Body)
		}
	}

	rec = requestSshEndpoint(env.engine, http.MethodDelete, fmt.Sprintf("/api/ssh/credentials?id=%d", first.ID), "")
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "已删除") {
		t.Fatalf("delete status = %d; body = %s", rec.Code, rec.Body)
	}
	rec = requestSshEndpoint(env.engine, http.MethodDelete, fmt.Sprintf("/api/ssh/credentials?id=%d", first.ID), "")
	if rec.Code != http.StatusInternalServerError || !strings.Contains(rec.Body.String(), "不存在") {
		t.Fatalf("delete missing status = %d; body = %s", rec.Code, rec.Body)
	}
	rec = requestSshEndpoint(env.engine, http.MethodGet, "/api/ssh/credentials?node_id=node-1", "")
	if err := json.Unmarshal(rec.Body.Bytes(), &list); err != nil || len(list) != 2 {
		t.Fatalf("list after delete len = %d; err = %v", len(list), err)
	}
}

func TestSshCredentialRoutesPropagateRepositoryErrors(t *testing.T) {
	engine := newFailingSshTestEngine(t, errors.New("repository unavailable"))

	for _, tc := range []struct {
		name   string
		method string
		target string
		body   string
	}{
		{name: "list", method: http.MethodGet, target: "/api/ssh/credentials?node_id=node-1"},
		{name: "create", method: http.MethodPost, target: "/api/ssh/credentials", body: `{"node_id":"node-1","host":"10.0.0.5","username":"root","password":"pw"}`},
		{name: "delete", method: http.MethodDelete, target: "/api/ssh/credentials?id=1"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rec := requestSshEndpoint(engine, tc.method, tc.target, tc.body)
			if rec.Code != http.StatusInternalServerError || !strings.Contains(rec.Body.String(), "repository unavailable") {
				t.Fatalf("status = %d; body = %s", rec.Code, rec.Body)
			}
		})
	}
}

func TestSshKnownHostRoutesListResetAndValidate(t *testing.T) {
	env := newSshTestEnv(t)

	rec := requestSshEndpoint(env.engine, http.MethodGet, "/api/ssh/known-hosts", "")
	if rec.Code != http.StatusOK || strings.TrimSpace(rec.Body.String()) != "[]" {
		t.Fatalf("empty known hosts status = %d; body = %s", rec.Code, rec.Body)
	}

	if err := env.repo.UpsertSshHostKey(&sqlite.SshHostKeyRecord{
		Host: "Example.COM", Port: 22, KeyType: "ssh-ed25519", PublicKey: "AAAA", Fingerprint: "SHA256:one",
	}); err != nil {
		t.Fatal(err)
	}
	if err := env.repo.UpsertSshHostKey(&sqlite.SshHostKeyRecord{
		Host: "host2.example", Port: 2222, KeyType: "ssh-rsa", PublicKey: "BBBB", Fingerprint: "SHA256:two",
	}); err != nil {
		t.Fatal(err)
	}

	rec = requestSshEndpoint(env.engine, http.MethodGet, "/api/ssh/known-hosts", "")
	var known []sqlite.SshHostKeyRecord
	if err := json.Unmarshal(rec.Body.Bytes(), &known); err != nil || rec.Code != http.StatusOK || len(known) != 2 {
		t.Fatalf("known hosts status = %d; len = %d; err = %v; body = %s", rec.Code, len(known), err, rec.Body)
	}
	if known[0].Host != "example.com" || known[0].Port != 22 || known[0].Fingerprint != "SHA256:one" {
		t.Fatalf("unexpected first known host: %+v", known[0])
	}

	for _, target := range []string{
		"/api/ssh/known-hosts",
		"/api/ssh/known-hosts?host=",
		"/api/ssh/known-hosts?host=%20%20",
	} {
		rec := requestSshEndpoint(env.engine, http.MethodDelete, target, "")
		if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "host 不能为空") {
			t.Errorf("delete %q: status = %d; body = %s", target, rec.Code, rec.Body)
		}
	}
	for _, port := range []string{"abc", "0", "-1", "65536", "22.5"} {
		target := "/api/ssh/known-hosts?host=example.com&port=" + port
		rec := requestSshEndpoint(env.engine, http.MethodDelete, target, "")
		if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "port 无效") {
			t.Errorf("delete port %q: status = %d; body = %s", port, rec.Code, rec.Body)
		}
	}

	rec = requestSshEndpoint(env.engine, http.MethodDelete, "/api/ssh/known-hosts?host=%20Example.COM%20", "")
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "已重置主机密钥指纹") {
		t.Fatalf("reset default port status = %d; body = %s", rec.Code, rec.Body)
	}
	rec = requestSshEndpoint(env.engine, http.MethodGet, "/api/ssh/known-hosts", "")
	if err := json.Unmarshal(rec.Body.Bytes(), &known); err != nil || len(known) != 1 || known[0].Host != "host2.example" {
		t.Fatalf("known hosts after reset: len=%d err=%v body=%s", len(known), err, rec.Body)
	}

	rec = requestSshEndpoint(env.engine, http.MethodDelete, "/api/ssh/known-hosts?host=missing.example&port=22", "")
	if rec.Code != http.StatusNotFound || !strings.Contains(rec.Body.String(), "不存在") {
		t.Fatalf("reset missing host status = %d; body = %s", rec.Code, rec.Body)
	}

	rec = requestSshEndpoint(env.engine, http.MethodDelete, "/api/ssh/known-hosts?host=host2.example&port=2222", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("reset explicit port status = %d; body = %s", rec.Code, rec.Body)
	}
	rec = requestSshEndpoint(env.engine, http.MethodGet, "/api/ssh/known-hosts", "")
	if strings.TrimSpace(rec.Body.String()) != "[]" {
		t.Fatalf("known hosts after explicit reset = %s", rec.Body)
	}
}

func TestSshKnownHostRoutesPropagateRepositoryErrors(t *testing.T) {
	engine := newFailingSshTestEngine(t, errors.New("known hosts unavailable"))

	rec := requestSshEndpoint(engine, http.MethodGet, "/api/ssh/known-hosts", "")
	if rec.Code != http.StatusInternalServerError || !strings.Contains(rec.Body.String(), "known hosts unavailable") {
		t.Fatalf("list status = %d; body = %s", rec.Code, rec.Body)
	}
	rec = requestSshEndpoint(engine, http.MethodDelete, "/api/ssh/known-hosts?host=example.com", "")
	if rec.Code != http.StatusNotFound || !strings.Contains(rec.Body.String(), "known hosts unavailable") {
		t.Fatalf("delete status = %d; body = %s", rec.Code, rec.Body)
	}
}

func TestResolveSshConnParamsPrefersCredentialAndNormalizesHostPort(t *testing.T) {
	env := newSshTestEnv(t)
	saved, err := env.svc.SaveCredential("node-1", "saved.example.com", 2200, "saved-user", "saved-pass")
	if err != nil {
		t.Fatal(err)
	}
	r := handlers{app: &config.App{SshService: env.svc}}

	host, port, user, pass, err := r.resolveSshConnParams(saved.ID, "ignored.example.com", 22, "ignored", "ignored")
	if err != nil || host != "saved.example.com" || port != 2200 || user != "saved-user" || pass != "saved-pass" {
		t.Fatalf("credential params = (%q,%d,%q,%q,%v)", host, port, user, pass, err)
	}
	if _, _, _, _, err := r.resolveSshConnParams(9999, "", 0, "", ""); err == nil {
		t.Fatal("missing credential id must fail")
	}

	badID, err := env.repo.CreateSshCredential(&sqlite.SshCredentialRecord{
		NodeID: "node-1", Host: "bad.example.com", Port: 22, Username: "u", PasswordEnc: "not-valid-base64!!!",
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, _, _, _, err := r.resolveSshConnParams(badID, "", 0, "", ""); err == nil {
		t.Fatal("corrupted credential password must fail")
	}

	for _, tc := range []struct {
		name     string
		host     string
		port     int
		user     string
		wantHost string
		wantPort int
	}{
		{name: "splits host and valid port", host: "target.example.com:2222", user: "root", wantHost: "target.example.com", wantPort: 2222},
		{name: "drops invalid embedded port", host: "target.example.com:99999", user: "root", wantHost: "target.example.com", wantPort: 22},
		{name: "drops non-numeric embedded port", host: "target.example.com:abc", user: "root", wantHost: "target.example.com", wantPort: 22},
		{name: "keeps explicit valid port", host: " target.example.com ", port: 2200, user: "root", wantHost: "target.example.com", wantPort: 2200},
		{name: "normalizes invalid explicit port", host: "target.example.com", port: 70000, user: "root", wantHost: "target.example.com", wantPort: 22},
		{name: "supports ipv6 host port", host: "[2001:db8::1]:2222", user: "root", wantHost: "2001:db8::1", wantPort: 2222},
	} {
		t.Run(tc.name, func(t *testing.T) {
			host, port, user, pass, err := r.resolveSshConnParams(0, tc.host, tc.port, tc.user, "pw")
			if err != nil || host != tc.wantHost || port != tc.wantPort || user != tc.user || pass != "pw" {
				t.Fatalf("params = (%q,%d,%q,%q,%v); want host=%q port=%d", host, port, user, pass, err, tc.wantHost, tc.wantPort)
			}
		})
	}

	for _, tc := range []struct {
		name string
		host string
		user string
	}{
		{name: "missing host", host: "", user: "root"},
		{name: "blank host", host: "   ", user: "root"},
		{name: "missing user", host: "target.example.com", user: ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if _, _, _, _, err := r.resolveSshConnParams(0, tc.host, 22, tc.user, "pw"); err == nil {
				t.Fatal("expected validation error")
			}
		})
	}
}

func TestSshFriendlyErrorMapsKnownDialFailures(t *testing.T) {
	for _, tc := range []struct {
		name string
		err  error
		want string
	}{
		{name: "authentication failure", err: errors.New("ssh: handshake failed: unable to authenticate"), want: "认证失败：用户名或密码错误"},
		{name: "connection refused", err: errors.New("dial tcp 10.0.0.1:22: connection refused"), want: "连接被拒绝：请确认目标主机的 SSH 服务已启动且端口正确"},
		{name: "io timeout", err: errors.New("dial tcp 10.0.0.1:22: i/o timeout"), want: "连接超时：目标主机不可达或端口不通"},
		{name: "operation timed out", err: errors.New("dial tcp: operation timed out"), want: "连接超时：目标主机不可达或端口不通"},
		{name: "no route to host", err: errors.New("dial tcp: no route to host"), want: "无法到达目标主机（no route to host）"},
		{name: "unknown error passes through", err: errors.New("some other failure"), want: "some other failure"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := sshFriendlyError(tc.err); got != tc.want {
				t.Fatalf("sshFriendlyError(%q) = %q; want %q", tc.err, got, tc.want)
			}
		})
	}
}
