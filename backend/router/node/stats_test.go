package node_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"

	"rabbit-panel/config"
	"rabbit-panel/middleware"
	model "rabbit-panel/model/node"
	"rabbit-panel/router"
	"rabbit-panel/router/node"
	nodes "rabbit-panel/service/node"
)

func TestStatsFollowSelectedWorkerButUpdateCheckStaysLocal(t *testing.T) {
	t.Setenv("NODE_ALLOW_LOOPBACK", "true")
	gin.SetMode(gin.TestMode)
	const secret = "stats-test-node-01234567890123456789"
	jwt := []byte("stats-test-user-01234567890123456789")
	worker := &config.App{Mode: "worker", Engine: gin.New(), NodeSecret: secret, JWTSecret: jwt}
	router.NewRouter(worker).Register()
	remote := httptest.NewServer(worker.Engine)
	defer remote.Close()

	master := &config.App{Mode: "master", Engine: gin.New(), NodeSecret: secret, JWTSecret: jwt}
	master.NodeService = nodes.New(&proxyTestDocker{}, nil, "master", secret, "local:3958", "127.0.0.1", "3958")
	master.NodeService.RegisterNode(&model.NodeInfo{
		ID: "edge", Name: "edge", Address: strings.TrimPrefix(remote.URL, "http://"),
		Mode: model.ModeWorker, Status: model.NodeStatusOnline,
	})
	master.Engine.Use(node.Proxy(master))
	local := func(c *gin.Context) { c.String(http.StatusOK, "local") }
	master.Engine.GET("/api/system/stats", local)
	master.Engine.GET("/api/system/update/check", local)
	srv := httptest.NewServer(master.Engine)
	defer srv.Close()
	token, err := middleware.GenerateToken("admin", false, jwt)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		path, target string
		wantRemote   bool
	}{
		{"/api/system/stats?_t=123", "edge", true},
		{"/api/system/stats", "", false},
		{"/api/system/update/check", "edge", false},
	} {
		t.Run(tc.path, func(t *testing.T) {
			req, err := http.NewRequest(http.MethodGet, srv.URL+tc.path, nil)
			if err != nil {
				t.Fatal(err)
			}
			req.Header.Set("Authorization", "Bearer "+token)
			req.Header.Set("X-Target-Node", tc.target)
			res, err := srv.Client().Do(req)
			if err != nil {
				t.Fatal(err)
			}
			defer res.Body.Close()
			if res.StatusCode != http.StatusOK {
				t.Fatalf("HTTP %d", res.StatusCode)
			}
			if !tc.wantRemote {
				if !strings.HasPrefix(res.Header.Get("Content-Type"), "text/plain") {
					t.Fatal("expected local handler")
				}
				return
			}
			var stats model.SystemStats
			if err := json.NewDecoder(res.Body).Decode(&stats); err != nil || stats.Time == "" {
				t.Fatalf("expected worker stats, got time=%q err=%v", stats.Time, err)
			}
			if !strings.Contains(res.Header.Get("Cache-Control"), "no-store") {
				t.Error("stats must not be cached")
			}
		})
	}
}
