package container

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/docker/docker/client"
	"github.com/gin-gonic/gin"

	"rabbit-panel/config"
	cacherepo "rabbit-panel/repository/cache"
	dockerrepo "rabbit-panel/repository/docker"
	containerservice "rabbit-panel/service/container"
)

func containerPruneRoutes(t *testing.T, daemon http.HandlerFunc) (*gin.Engine, cacherepo.Repository) {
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
	cache := cacherepo.New()
	app := &config.App{ContainerService: containerservice.New(dockerrepo.New(cli), cache)}
	gin.SetMode(gin.TestMode)
	engine := gin.New()
	RegisterRead(engine.Group("/api"), app)
	RegisterOperations(engine.Group("/api"), app)
	return engine, cache
}

func requestContainerPrune(engine *gin.Engine, body string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodPost, "/api/containers/prune", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	engine.ServeHTTP(rec, req)
	return rec
}

func TestContainerPruneValidationCacheAndReports(t *testing.T) {
	calls := 0
	engine, cache := containerPruneRoutes(t, func(w http.ResponseWriter, r *http.Request) {
		calls++
		w.Header().Set("Content-Type", "application/json")
		w.Write([]byte(`{"ContainersDeleted":["c1","c2"],"SpaceReclaimed":2048}`))
	})
	for _, body := range []string{"", "null", `{"all":true}`, `{}{}`} {
		if rec := requestContainerPrune(engine, body); rec.Code != http.StatusBadRequest {
			t.Errorf("invalid body %q returned %d", body, rec.Code)
		}
	}
	if calls != 0 {
		t.Fatalf("invalid requests hit Docker %d times", calls)
	}

	cache.SetContainers(nil)
	if rec := requestContainerPrune(engine, `{}`); rec.Code != http.StatusOK || rec.Body.String() != `{"containersDeleted":["c1","c2"],"spaceReclaimed":2048}` {
		t.Fatalf("unexpected prune response: %d %s", rec.Code, rec.Body)
	}
	if _, _, ok := cache.GetContainers(); ok {
		t.Fatal("container cache was not invalidated")
	}

	engine, _ = containerPruneRoutes(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.Write([]byte(`{"ContainersDeleted":null,"SpaceReclaimed":0}`))
	})
	if rec := requestContainerPrune(engine, `{}`); rec.Code != http.StatusOK || rec.Body.String() != `{"containersDeleted":[],"spaceReclaimed":0}` {
		t.Fatalf("empty report not normalized: %d %s", rec.Code, rec.Body)
	}

	engine, _ = containerPruneRoutes(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusInternalServerError)
		w.Write([]byte(`{"message":"container prune failed"}`))
	})
	if rec := requestContainerPrune(engine, `{}`); rec.Code != http.StatusInternalServerError || !strings.Contains(rec.Body.String(), "container prune failed") {
		t.Fatalf("lost Docker error: %d %s", rec.Code, rec.Body)
	}
}

func TestContainersListRefreshBypassesAndUpdatesCache(t *testing.T) {
	engine, cache := containerPruneRoutes(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if strings.HasSuffix(r.URL.Path, "/containers/json") {
			w.Write([]byte(`[{"Id":"0123456789abcdef","Names":["/fresh"],"State":"dead"}]`))
			return
		}
		t.Errorf("unexpected Docker request: %s", r.URL.Path)
		w.WriteHeader(http.StatusNotFound)
	})
	cache.SetContainers(nil)
	for _, tc := range []struct {
		query     string
		wantFresh bool
	}{{"?refresh=false", false}, {"?refresh=true", true}, {"", true}} {
		rec := httptest.NewRecorder()
		engine.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/containers"+tc.query, nil))
		if rec.Code != http.StatusOK || strings.Contains(rec.Body.String(), `"state":"dead"`) != tc.wantFresh {
			t.Errorf("GET with query %q: %d %s", tc.query, rec.Code, rec.Body)
		}
	}
}
