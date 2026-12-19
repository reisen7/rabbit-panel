package image

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/docker/docker/api/types/filters"
	"github.com/docker/docker/client"
	"github.com/gin-gonic/gin"

	"rabbit-panel/config"
	cacherepo "rabbit-panel/repository/cache"
	dockerrepo "rabbit-panel/repository/docker"
	dockerservice "rabbit-panel/service/docker"
)

func imagePruneRoutes(t *testing.T, daemon http.HandlerFunc) (*gin.Engine, cacherepo.Repository) {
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
	app := &config.App{ImageService: dockerservice.NewImageService(dockerrepo.New(cli), cache)}
	gin.SetMode(gin.TestMode)
	engine := gin.New()
	RegisterRead(engine.Group("/api"), app)
	RegisterOperations(engine.Group("/api"), app)
	return engine, cache
}

func requestImagePrune(engine *gin.Engine, body string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodPost, "/api/images/prune", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	engine.ServeHTTP(rec, req)
	return rec
}

func TestImagePruneFiltersAndRejectsInvalidBodies(t *testing.T) {
	var seen []string
	engine, cache := imagePruneRoutes(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || !strings.HasSuffix(r.URL.Path, "/images/prune") {
			t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
			return
		}
		f, err := filters.FromJSON(r.URL.Query().Get("filters"))
		if err != nil {
			t.Errorf("invalid filters: %v", err)
		}
		seen = append(seen, strings.Join(f.Get("dangling"), ","))
		w.Header().Set("Content-Type", "application/json")
		w.Write([]byte(`{"ImagesDeleted":[{"Untagged":"nginx:old"},{"Untagged":"nginx:old"},{"Deleted":"sha256:aaa"},{"Deleted":"sha256:bbb"}],"SpaceReclaimed":4096}`))
	})

	for _, body := range []string{"", "null", `{"unknown":true}`, `{}{}`} {
		if rec := requestImagePrune(engine, body); rec.Code != http.StatusBadRequest {
			t.Errorf("invalid body %q returned %d", body, rec.Code)
		}
	}
	if len(seen) != 0 {
		t.Fatalf("invalid requests hit Docker: %v", seen)
	}

	cache.SetImages(nil)
	rec := requestImagePrune(engine, `{"includeUnused":false}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("dangling prune: %d %s", rec.Code, rec.Body)
	}
	var res struct {
		ImagesDeleted  []string `json:"imagesDeleted"`
		SpaceReclaimed uint64   `json:"spaceReclaimed"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &res); err != nil {
		t.Fatal(err)
	}
	if len(res.ImagesDeleted) != 3 || res.ImagesDeleted[0] != "nginx:old" || res.SpaceReclaimed != 4096 {
		t.Fatalf("unexpected result: %+v", res)
	}
	if _, _, ok := cache.GetImages(); ok {
		t.Fatal("image cache was not invalidated")
	}

	rec = requestImagePrune(engine, `{"includeUnused":true}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("unused prune: %d %s", rec.Code, rec.Body)
	}
	if strings.Join(seen, "|") != "true|false" {
		t.Fatalf("unexpected dangling filters: %v", seen)
	}
}

func TestImagePruneEmptyAndErrorReports(t *testing.T) {
	engine, _ := imagePruneRoutes(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.Write([]byte(`{"ImagesDeleted":null,"SpaceReclaimed":0}`))
	})
	if rec := requestImagePrune(engine, `{}`); rec.Code != http.StatusOK || rec.Body.String() != `{"imagesDeleted":[],"spaceReclaimed":0}` {
		t.Fatalf("empty report not normalized: %d %s", rec.Code, rec.Body)
	}

	engine, _ = imagePruneRoutes(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusInternalServerError)
		w.Write([]byte(`{"message":"image prune failed"}`))
	})
	if rec := requestImagePrune(engine, `{}`); rec.Code != http.StatusInternalServerError || !strings.Contains(rec.Body.String(), "image prune failed") {
		t.Fatalf("lost Docker error: %d %s", rec.Code, rec.Body)
	}
}

func TestImagesListRefreshBypassesAndUpdatesCache(t *testing.T) {
	engine, cache := imagePruneRoutes(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if strings.HasSuffix(r.URL.Path, "/images/json") {
			w.Write([]byte(`[{"Id":"sha256:fresh","RepoTags":["test:fresh"]}]`))
			return
		}
		if strings.HasSuffix(r.URL.Path, "/containers/json") {
			w.Write([]byte(`[]`))
			return
		}
		t.Errorf("unexpected Docker request: %s", r.URL.Path)
		w.WriteHeader(http.StatusNotFound)
	})
	cache.SetImages(nil)
	for _, tc := range []struct {
		query     string
		wantFresh bool
	}{{"?refresh=false", false}, {"?refresh=true", true}, {"", true}} {
		rec := httptest.NewRecorder()
		engine.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/images"+tc.query, nil))
		if rec.Code != http.StatusOK || strings.Contains(rec.Body.String(), `test`) != tc.wantFresh {
			t.Errorf("GET with query %q: %d %s", tc.query, rec.Code, rec.Body)
		}
	}
}
