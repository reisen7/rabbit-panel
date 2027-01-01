package middleware

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/gorilla/websocket"
)

func TestSecurityHeadersOnlyEnableHSTSForHTTPS(t *testing.T) {
	const hsts = "max-age=31536000; includeSubDomains"
	for _, tc := range []struct {
		name                 string
		tlsEnabled           bool
		url, proto, wantHSTS string
	}{
		{"plain HTTP", false, "http://panel/", "", ""},
		{"forwarded HTTP", false, "http://panel/", "http", ""},
		{"configured TLS", true, "http://panel/", "", hsts},
		{"request TLS", false, "https://panel/", "", hsts},
		{"forwarded HTTPS", false, "http://panel/", "HtTpS", hsts},
	} {
		t.Run(tc.name, func(t *testing.T) {
			engine := gin.New()
			engine.Use(SecurityHeadersMiddleware(tc.tlsEnabled))
			engine.GET("/", func(c *gin.Context) { c.String(http.StatusOK, "ok") })
			req := httptest.NewRequest(http.MethodGet, tc.url, nil)
			req.Header.Set("X-Forwarded-Proto", tc.proto)
			rec := httptest.NewRecorder()
			engine.ServeHTTP(rec, req)
			if rec.Code != http.StatusOK || rec.Body.String() != "ok" {
				t.Fatalf("unexpected response: %d %q", rec.Code, rec.Body.String())
			}
			header := rec.Result().Header
			for name, want := range map[string]string{
				"X-Content-Type-Options":    "nosniff",
				"X-Frame-Options":           "DENY",
				"Referrer-Policy":           "no-referrer",
				"Permissions-Policy":        "camera=(), microphone=(), geolocation=()",
				"Content-Security-Policy":   "default-src 'self'; script-src 'self'; style-src 'self' 'unsafe-inline'; img-src 'self' data: blob:; font-src 'self' data:; connect-src 'self' ws: wss:; object-src 'none'; base-uri 'self'; form-action 'self'; frame-ancestors 'none'",
				"Strict-Transport-Security": tc.wantHSTS,
			} {
				if header.Get(name) != want || (len(header.Values(name)) != 0) != (want != "") {
					t.Errorf("%s = %q, want %q", name, header.Values(name), want)
				}
			}
		})
	}
}

func TestSecurityHeadersPreserveStreamFlushAndWebSocketUpgrade(t *testing.T) {
	engine := gin.New()
	engine.Use(SecurityHeadersMiddleware(false))
	engine.GET("/events", func(c *gin.Context) {
		c.SSEvent("status", "ok")
		c.Writer.Flush()
	})
	rec := httptest.NewRecorder()
	engine.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/events", nil))
	if !rec.Flushed || !strings.HasPrefix(rec.Result().Header.Get("Content-Type"), "text/event-stream") || !strings.Contains(rec.Body.String(), "data:ok") {
		t.Fatal("SSE event did not flush")
	}

	engine.GET("/ws", func(c *gin.Context) {
		upgrader := websocket.Upgrader{}
		conn, err := upgrader.Upgrade(c.Writer, c.Request, nil)
		if err != nil {
			t.Error(err)
			return
		}
		defer conn.Close()
		if err := conn.WriteMessage(websocket.TextMessage, []byte("ok")); err != nil {
			t.Error(err)
		}
	})
	server := httptest.NewServer(engine)
	defer server.Close()
	conn, _, err := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(server.URL, "http")+"/ws", nil)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	if _, msg, err := conn.ReadMessage(); err != nil || string(msg) != "ok" {
		t.Fatalf("WebSocket message = %q, err = %v", msg, err)
	}
}
