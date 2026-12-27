package ssh

import (
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	ws "github.com/gorilla/websocket"

	"rabbit-panel/config"
	"rabbit-panel/middleware"
	"rabbit-panel/repository/sqlite"
	sshservice "rabbit-panel/service/ssh"
)

type terminalTestEnv struct {
	engine    *gin.Engine
	server    *httptest.Server
	repo      *sqlite.Store
	svc       *sshservice.Service
	jwtSecret []byte
	token     string
}

func newTerminalTestEnv(t *testing.T) *terminalTestEnv {
	t.Helper()
	dir := t.TempDir()
	repo, err := sqlite.New(dir + "/auth.db")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = repo.Close() })
	svc, err := sshservice.New(repo, dir)
	if err != nil {
		t.Fatal(err)
	}
	secret := []byte("terminal-test-secret")
	token, err := middleware.GenerateToken("admin", false, secret)
	if err != nil {
		t.Fatal(err)
	}
	gin.SetMode(gin.TestMode)
	engine := gin.New()
	Register(engine.Group("/api"), &config.App{SshService: svc, JWTSecret: secret})
	server := httptest.NewServer(engine)
	t.Cleanup(server.Close)
	return &terminalTestEnv{engine: engine, server: server, repo: repo, svc: svc, jwtSecret: secret, token: token}
}

func (e *terminalTestEnv) terminalURL(token string) string {
	base := "ws" + strings.TrimPrefix(e.server.URL, "http") + "/api/ssh/terminal"
	if token == "" {
		return base
	}
	return base + "?token=" + url.QueryEscape(token)
}

func (e *terminalTestEnv) dial(t *testing.T, token, origin string) (*ws.Conn, *http.Response, error) {
	t.Helper()
	header := http.Header{}
	if origin != "" {
		header.Set("Origin", origin)
	}
	dialer := ws.Dialer{HandshakeTimeout: 2 * time.Second}
	return dialer.Dial(e.terminalURL(token), header)
}

func readWSText(t *testing.T, conn *ws.Conn) string {
	t.Helper()
	if err := conn.SetReadDeadline(time.Now().Add(2 * time.Second)); err != nil {
		t.Fatal(err)
	}
	_, data, err := conn.ReadMessage()
	if err != nil {
		t.Fatalf("read websocket message: %v", err)
	}
	return string(data)
}

func TestSshTerminalWSRejectsMissingOrInvalidToken(t *testing.T) {
	env := newTerminalTestEnv(t)
	for _, tc := range []struct {
		name  string
		token string
	}{
		{name: "missing token", token: ""},
		{name: "malformed token", token: "not-a-jwt"},
		{name: "signed with other secret", token: func() string {
			token, err := middleware.GenerateToken("admin", false, []byte("wrong-secret"))
			if err != nil {
				t.Fatal(err)
			}
			return token
		}()},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rec := httptest.NewRecorder()
			target := "/api/ssh/terminal"
			if tc.token != "" {
				target += "?token=" + url.QueryEscape(tc.token)
			}
			env.engine.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, target, nil))
			if rec.Code != http.StatusUnauthorized || !strings.Contains(rec.Body.String(), "未授权") {
				t.Fatalf("status = %d; body = %s", rec.Code, rec.Body)
			}
		})
	}
}

func TestSshTerminalWSRejectsCrossOriginHandshake(t *testing.T) {
	env := newTerminalTestEnv(t)
	conn, resp, err := env.dial(t, env.token, "http://evil.example")
	if err == nil {
		conn.Close()
		t.Fatal("cross-origin websocket handshake must fail")
	}
	if resp == nil || resp.StatusCode != http.StatusForbidden {
		t.Fatalf("response = %+v; want 403", resp)
	}
}

func TestSshTerminalWSAcceptsSameOriginAndHandlesFirstMessage(t *testing.T) {
	env := newTerminalTestEnv(t)
	origin := "http://" + strings.TrimPrefix(env.server.URL, "http://")
	conn, resp, err := env.dial(t, env.token, origin)
	if err != nil {
		t.Fatalf("same-origin dial failed: %v (resp=%+v)", err, resp)
	}
	defer conn.Close()

	if err := conn.WriteMessage(ws.TextMessage, []byte(`{"type":"connect","host":"","username":""}`)); err != nil {
		t.Fatal(err)
	}
	if got := readWSText(t, conn); !strings.Contains(got, "主机与用户名不能为空") {
		t.Fatalf("message = %q; want host/username validation error", got)
	}
}

func TestSshTerminalWSRejectsMalformedConnectMessages(t *testing.T) {
	env := newTerminalTestEnv(t)
	for _, tc := range []struct {
		name        string
		messageType int
		body        string
		want        string
	}{
		{name: "binary first frame", messageType: ws.BinaryMessage, body: `{"type":"connect"}`, want: "连接参数超时或格式错误"},
		{name: "empty text frame", messageType: ws.TextMessage, body: ``, want: "连接参数格式错误"},
		{name: "invalid JSON", messageType: ws.TextMessage, body: `{`, want: "连接参数格式错误"},
		{name: "wrong type", messageType: ws.TextMessage, body: `{"type":"resize","cols":80,"rows":24}`, want: "连接参数格式错误"},
		{name: "missing type", messageType: ws.TextMessage, body: `{"host":"example.com"}`, want: "连接参数格式错误"},
		{name: "missing host", messageType: ws.TextMessage, body: `{"type":"connect","host":"","username":"root","password":"pw"}`, want: "主机与用户名不能为空"},
		{name: "blank host", messageType: ws.TextMessage, body: `{"type":"connect","host":"   ","username":"root","password":"pw"}`, want: "主机与用户名不能为空"},
		{name: "missing username", messageType: ws.TextMessage, body: `{"type":"connect","host":"example.com","username":"","password":"pw"}`, want: "主机与用户名不能为空"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			conn, resp, err := env.dial(t, env.token, "")
			if err != nil {
				t.Fatalf("dial failed: %v (resp=%+v)", err, resp)
			}
			defer conn.Close()
			if err := conn.WriteMessage(tc.messageType, []byte(tc.body)); err != nil {
				t.Fatal(err)
			}
			if got := readWSText(t, conn); !strings.Contains(got, tc.want) {
				t.Fatalf("message = %q; want %q", got, tc.want)
			}
		})
	}
}

func TestSshTerminalWSReportsCredentialLookupErrors(t *testing.T) {
	env := newTerminalTestEnv(t)
	badID, err := env.repo.CreateSshCredential(&sqlite.SshCredentialRecord{
		NodeID: "node-1", Host: "example.com", Port: 22, Username: "root", PasswordEnc: "not-valid-base64!!!",
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name string
		body string
		want string
	}{
		{name: "nonexistent credential", body: `{"type":"connect","credential_id":9999}`, want: "查询 SSH 凭证失败"},
		{name: "corrupted credential password", body: `{"type":"connect","credential_id":` + itoa(badID) + `}`, want: "SSH 密码数据损坏"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			conn, resp, err := env.dial(t, env.token, "")
			if err != nil {
				t.Fatalf("dial failed: %v (resp=%+v)", err, resp)
			}
			defer conn.Close()
			if err := conn.WriteMessage(ws.TextMessage, []byte(tc.body)); err != nil {
				t.Fatal(err)
			}
			got := readWSText(t, conn)
			if !strings.Contains(got, "Error:") || !strings.Contains(got, tc.want) {
				t.Fatalf("message = %q; want Error containing %q", got, tc.want)
			}
		})
	}
}

func TestSshTerminalWSReturnsErrorWhenTargetUnreachable(t *testing.T) {
	env := newTerminalTestEnv(t)
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := listener.Addr().(*net.TCPAddr).Port
	listener.Close()

	conn, resp, err := env.dial(t, env.token, "")
	if err != nil {
		t.Fatalf("dial failed: %v (resp=%+v)", err, resp)
	}
	defer conn.Close()

	body, _ := json.Marshal(sshConnectMessage{
		Type: "connect", Host: "127.0.0.1", Port: port, Username: "root", Password: "pw",
	})
	if err := conn.WriteMessage(ws.TextMessage, body); err != nil {
		t.Fatal(err)
	}
	first := readWSText(t, conn)
	if !strings.Contains(first, "连接 root@127.0.0.1:") {
		t.Fatalf("connect banner = %q", first)
	}
	second := readWSText(t, conn)
	lowerSecond := strings.ToLower(second)
	if !strings.Contains(second, "Error:") ||
		!(strings.Contains(second, "连接被拒绝") || strings.Contains(second, "127.0.0.1") ||
			strings.Contains(lowerSecond, "refused") || strings.Contains(lowerSecond, "connect")) {
		t.Fatalf("failure message = %q; want connection failure error", second)
	}
}

func itoa(v int64) string {
	b, _ := json.Marshal(v)
	return string(b)
}
