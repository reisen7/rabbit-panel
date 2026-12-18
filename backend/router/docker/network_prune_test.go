package docker

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/docker/docker/client"
	"github.com/gin-gonic/gin"

	"rabbit-panel/config"
	dockerrepo "rabbit-panel/repository/docker"
	dockerservice "rabbit-panel/service/docker"
)

func networkRoutes(t *testing.T, daemon http.HandlerFunc) *gin.Engine {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/_ping" {
			w.Header().Set("Api-Version", "1.44")
			return
		}
		daemon(w, r)
	}))
	t.Cleanup(server.Close)
	cli, err := client.NewClientWithOpts(client.WithHost(server.URL), client.WithAPIVersionNegotiation())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { cli.Close() })
	app := &config.App{NetworkService: dockerservice.NewNetworkService(dockerrepo.New(cli))}
	gin.SetMode(gin.TestMode)
	engine := gin.New()
	RegisterResources(engine.Group("/api"), app)
	return engine
}

func requestNetworkPrune(engine *gin.Engine, body string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodPost, "/api/networks/prune", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	engine.ServeHTTP(rec, req)
	return rec
}

func TestNetworkPruneValidationAndReports(t *testing.T) {
	calls := 0
	engine := networkRoutes(t, func(w http.ResponseWriter, r *http.Request) {
		calls++
		w.Header().Set("Content-Type", "application/json")
		w.Write([]byte(`{"NetworksDeleted":["unused-net"]}`))
	})
	for _, body := range []string{"", "null", `{"force":true}`, `{}{}`} {
		if rec := requestNetworkPrune(engine, body); rec.Code != http.StatusBadRequest {
			t.Errorf("invalid body %q returned %d", body, rec.Code)
		}
	}
	if calls != 0 {
		t.Fatalf("invalid requests hit Docker %d times", calls)
	}
	if rec := requestNetworkPrune(engine, `{}`); rec.Code != http.StatusOK || rec.Body.String() != `{"networksDeleted":["unused-net"]}` {
		t.Fatalf("unexpected prune response: %d %s", rec.Code, rec.Body)
	}

	engine = networkRoutes(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.Write([]byte(`{"NetworksDeleted":null}`))
	})
	if rec := requestNetworkPrune(engine, `{}`); rec.Code != http.StatusOK || rec.Body.String() != `{"networksDeleted":[]}` {
		t.Fatalf("empty report not normalized: %d %s", rec.Code, rec.Body)
	}

	engine = networkRoutes(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusInternalServerError)
		w.Write([]byte(`{"message":"network prune failed"}`))
	})
	if rec := requestNetworkPrune(engine, `{}`); rec.Code != http.StatusInternalServerError || !strings.Contains(rec.Body.String(), "network prune failed") {
		t.Fatalf("lost Docker error: %d %s", rec.Code, rec.Body)
	}
}
