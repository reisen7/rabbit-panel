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
)

func diskUsageRoutes(t *testing.T, daemon http.HandlerFunc) *gin.Engine {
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
	app := &config.App{DockerRepo: dockerrepo.New(cli)}
	gin.SetMode(gin.TestMode)
	engine := gin.New()
	RegisterResources(engine.Group("/api"), app)
	return engine
}

func TestDiskUsageEndpointSummarizesDockerResponse(t *testing.T) {
	engine := diskUsageRoutes(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || !strings.HasSuffix(r.URL.Path, "/system/df") {
			t.Errorf("unexpected Docker request %s %s", r.Method, r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.Write([]byte(`{
			"Images":[{"Id":"sha256:a","Containers":1,"Size":100,"SharedSize":0},{"Id":"sha256:b","Containers":0,"Size":200,"SharedSize":50}],
			"Containers":[{"Id":"c1","State":"running","SizeRw":10},{"Id":"c2","State":"exited","SizeRw":20}],
			"Volumes":[{"Name":"v1","UsageData":{"RefCount":0,"Size":30}}],
			"BuildCache":[{"ID":"bc1","InUse":false,"Size":40}]
		}`))
	})

	rec := httptest.NewRecorder()
	engine.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/docker/disk-usage", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
	}
	body := rec.Body.String()
	for _, want := range []string{
		`"images":{"count":2,"activeCount":1,"totalSize":300,"reclaimableSize":150}`,
		`"containers":{"count":2,"activeCount":1,"totalSize":30,"reclaimableSize":20}`,
		`"volumes":{"count":1,"activeCount":0,"totalSize":30,"reclaimableSize":30}`,
		`"buildCache":{"count":1,"activeCount":0,"totalSize":40,"reclaimableSize":40}`,
		`"totalSize":400`,
		`"reclaimableSize":240`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("body missing %s: %s", want, body)
		}
	}
}

func TestDiskUsageEndpointPropagatesDockerError(t *testing.T) {
	engine := diskUsageRoutes(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusInternalServerError)
		w.Write([]byte(`{"message":"disk usage failed"}`))
	})
	rec := httptest.NewRecorder()
	engine.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/docker/disk-usage", nil))
	if rec.Code != http.StatusInternalServerError || !strings.Contains(rec.Body.String(), "disk usage failed") {
		t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
	}
}

func TestBuildCachePruneEndpointAcceptsOptionalBodyAndNormalizesReport(t *testing.T) {
	var seenAll []string
	calls := 0
	engine := diskUsageRoutes(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || !strings.HasSuffix(r.URL.Path, "/build/prune") {
			t.Errorf("unexpected Docker request %s %s", r.Method, r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
			return
		}
		calls++
		seenAll = append(seenAll, r.URL.Query().Get("all"))
		w.Header().Set("Content-Type", "application/json")
		if calls == 1 {
			w.Write([]byte(`{"CachesDeleted":["bc1","bc2"],"SpaceReclaimed":2048}`))
			return
		}
		w.Write([]byte(`{"CachesDeleted":null,"SpaceReclaimed":0}`))
	})

	for _, body := range []string{`{"unknown":true}`, `{}{}`, `not-json`, `null`} {
		req := httptest.NewRequest(http.MethodPost, "/api/docker/build-cache/prune", strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		engine.ServeHTTP(rec, req)
		if rec.Code != http.StatusBadRequest {
			t.Errorf("invalid body %q returned %d", body, rec.Code)
		}
	}
	if calls != 0 {
		t.Fatalf("invalid requests hit Docker %d times", calls)
	}

	rec := httptest.NewRecorder()
	engine.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/docker/build-cache/prune", nil))
	if rec.Code != http.StatusOK || rec.Body.String() != `{"cachesDeleted":["bc1","bc2"],"spaceReclaimed":2048}` {
		t.Fatalf("empty body response: %d %s", rec.Code, rec.Body.String())
	}

	req := httptest.NewRequest(http.MethodPost, "/api/docker/build-cache/prune", strings.NewReader(`{"all":true}`))
	req.Header.Set("Content-Type", "application/json")
	rec = httptest.NewRecorder()
	engine.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || rec.Body.String() != `{"cachesDeleted":[],"spaceReclaimed":0}` {
		t.Fatalf("all=true response: %d %s", rec.Code, rec.Body.String())
	}
	if len(seenAll) != 2 || seenAll[0] != "" || seenAll[1] != "1" {
		t.Fatalf("unexpected all query values: %v", seenAll)
	}
}

func TestBuildCachePruneEndpointPropagatesDockerError(t *testing.T) {
	engine := diskUsageRoutes(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusInternalServerError)
		w.Write([]byte(`{"message":"build prune failed"}`))
	})
	rec := httptest.NewRecorder()
	engine.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/docker/build-cache/prune", nil))
	if rec.Code != http.StatusInternalServerError || !strings.Contains(rec.Body.String(), "build prune failed") {
		t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
	}
}
