package config

import (
	"crypto/tls"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"
	"time"

	"github.com/gorilla/websocket"

	"rabbit-panel/config/https"
)

func TestRedirectHost(t *testing.T) {
	cases := []struct{ in, port, want string }{
		{"panel.example.com", "3958", "panel.example.com:3958"},
		{"panel.example.com:8080", "3958", "panel.example.com:3958"},
		{"panel.example.com", "443", "panel.example.com"},
		{"panel.example.com:80", "443", "panel.example.com"},
		{"[::1]:8080", "3958", "[::1]:3958"},
		{"", "3958", "localhost:3958"},
	}
	for _, c := range cases {
		if got := redirectHost(c.in, c.port); got != c.want {
			t.Errorf("redirectHost(%q, %q) = %q, want %q", c.in, c.port, got, c.want)
		}
	}
}

// WebSocket 终端依赖 HTTP/1.1 升级，验证 HTTPS 下仍可正常升级。
func TestHTTPSAllowsWebSocketUpgrade(t *testing.T) {
	dir := t.TempDir()
	tc := https.TLSConfig{
		Enabled:    true,
		SelfSigned: true,
		CertFile:   filepath.Join(dir, "server.crt"),
		KeyFile:    filepath.Join(dir, "server.key"),
	}
	if err := tc.Prepare(); err != nil {
		t.Fatalf("Prepare failed: %v", err)
	}

	upgrader := websocket.Upgrader{}
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := upgrader.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		defer conn.Close()
		_ = conn.WriteMessage(websocket.TextMessage, []byte("pong"))
	})

	app := &App{TLS: tc}
	srv := app.newServer("127.0.0.1:0", handler)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	defer ln.Close()
	go func() { _ = srv.ServeTLS(ln, tc.CertFile, tc.KeyFile) }()
	defer srv.Close()

	dialer := websocket.Dialer{
		TLSClientConfig:  &tls.Config{InsecureSkipVerify: true},
		HandshakeTimeout: 5 * time.Second,
	}
	conn, resp, err := dialer.Dial("wss://"+ln.Addr().String()+"/terminal", nil)
	if err != nil {
		status := 0
		if resp != nil {
			status = resp.StatusCode
		}
		t.Fatalf("websocket dial over TLS failed (status %d): %v", status, err)
	}
	defer conn.Close()

	if err := conn.SetReadDeadline(time.Now().Add(5 * time.Second)); err != nil {
		t.Fatalf("set deadline: %v", err)
	}
	_, msg, err := conn.ReadMessage()
	if err != nil {
		t.Fatalf("read message: %v", err)
	}
	if string(msg) != "pong" {
		t.Fatalf("unexpected message: %q", msg)
	}
}

// 校验 HTTPS 服务端确实只协商 HTTP/1.1。
func TestHTTPSNegotiatesHTTP11Only(t *testing.T) {
	dir := t.TempDir()
	tc := https.TLSConfig{
		Enabled:    true,
		SelfSigned: true,
		CertFile:   filepath.Join(dir, "server.crt"),
		KeyFile:    filepath.Join(dir, "server.key"),
	}
	if err := tc.Prepare(); err != nil {
		t.Fatalf("Prepare failed: %v", err)
	}

	app := &App{TLS: tc}
	srv := app.newServer("127.0.0.1:0", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, "ok")
	}))
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	defer ln.Close()
	go func() { _ = srv.ServeTLS(ln, tc.CertFile, tc.KeyFile) }()
	defer srv.Close()

	conn, err := tls.Dial("tcp", ln.Addr().String(), &tls.Config{
		InsecureSkipVerify: true,
		NextProtos:         []string{"h2", "http/1.1"},
	})
	if err != nil {
		t.Fatalf("tls dial: %v", err)
	}
	defer conn.Close()
	if proto := conn.ConnectionState().NegotiatedProtocol; proto != "http/1.1" {
		t.Fatalf("expected http/1.1 ALPN, got %q", proto)
	}
}

func TestRedirectHandler(t *testing.T) {
	app := &App{Port: "3958", RedirectPort: "8443"}
	app.TLS.Enabled = true
	handler := app.redirectHandler()

	req := httptest.NewRequest(http.MethodGet, "/dashboard?tab=1", nil)
	req.Host = "panel.example.com"
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusMovedPermanently {
		t.Fatalf("expected 301, got %d", rec.Code)
	}
	if loc := rec.Header().Get("Location"); loc != "https://panel.example.com:8443/dashboard?tab=1" {
		t.Fatalf("unexpected redirect target: %s", loc)
	}

	health := httptest.NewRequest(http.MethodGet, "/api/health", nil)
	health.Host = "panel.example.com"
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, health)
	if rec.Code != http.StatusOK || rec.Body.String() != "OK" {
		t.Fatalf("health on redirect port should return OK, got %d %q", rec.Code, rec.Body.String())
	}
}
