package node_test

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"

	"rabbit-panel/config"
	model "rabbit-panel/model/node"
	cacherepo "rabbit-panel/repository/cache"
	"rabbit-panel/router/node"
	nodes "rabbit-panel/service/node"
)

func TestHandleNodeHeartbeat_UnregisteredReturns404(t *testing.T) {
	gin.SetMode(gin.TestMode)

	ns := nodes.New(&proxyTestDocker{}, cacherepo.New(), model.ModeMaster, "secret", "master:3958", "0.0.0.0", "3958")
	app := &config.App{NodeService: ns}
	engine := gin.New()
	node.RegisterWorkerAPI(engine.Group("/api"), app)

	req := httptest.NewRequest(http.MethodPost, "/api/nodes/heartbeat", strings.NewReader(`{"node_id":"worker-ghost:3958","cpu":10,"memory":20,"disk":30,"containers":1}`))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	engine.ServeHTTP(rec, req)

	if rec.Code != http.StatusNotFound {
		t.Fatalf("expected 404 for unregistered worker heartbeat, got %d: %s", rec.Code, rec.Body.String())
	}
}
