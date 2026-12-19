package notify

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"rabbit-panel/service/notify"
)

func TestNotifyTestEndpointSelectsWebhookAndRejectsBlockedDestination(t *testing.T) {
	router := gin.New()
	Register(router.Group("/api"), notify.New())
	cases := []struct{ body, want string }{
		{`{"channel":"webhook","webhook":{"url":"http://169.254.169.254/","allow_private":true}}`, "目标地址受限"},
		{`{"channel":"invalid"}`, "不支持的通知渠道"},
	}
	for _, tc := range cases {
		req := httptest.NewRequest(http.MethodPost, "/api/settings/notify/test", strings.NewReader(tc.body))
		req.Header.Set("Content-Type", "application/json")
		res := httptest.NewRecorder()
		router.ServeHTTP(res, req)
		if res.Code != http.StatusBadRequest || !strings.Contains(res.Body.String(), tc.want) {
			t.Fatalf("status=%d body=%s; want 400 and %s", res.Code, res.Body, tc.want)
		}
	}
}
