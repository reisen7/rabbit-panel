package image

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/docker/docker/api/types"
	"github.com/docker/docker/api/types/container"
	"github.com/docker/docker/api/types/image"
	"github.com/docker/docker/errdefs"
	"github.com/docker/go-connections/nat"
	"github.com/gin-gonic/gin"

	"rabbit-panel/config"
	"rabbit-panel/repository/cache"
	dockerrepo "rabbit-panel/repository/docker"
	dockerservice "rabbit-panel/service/docker"
)

type inspectDocker struct {
	dockerrepo.Repository

	inspect    types.ImageInspect
	inspectErr error
	history    []image.HistoryResponseItem
	historyErr error
	calls      int
}

func (d *inspectDocker) ImageInspectWithRaw(context.Context, string) (types.ImageInspect, []byte, error) {
	d.calls++
	return d.inspect, nil, d.inspectErr
}

func (d *inspectDocker) ImageHistory(context.Context, string) ([]image.HistoryResponseItem, error) {
	d.calls++
	return d.history, d.historyErr
}

func newInspectEngine(repo *inspectDocker) *gin.Engine {
	gin.SetMode(gin.TestMode)
	engine := gin.New()
	RegisterRead(engine.Group("/api"), &config.App{
		ImageService: dockerservice.NewImageService(repo, cache.New()),
	})
	return engine
}

func TestImageInspectRejectsMissingID(t *testing.T) {
	repo := &inspectDocker{}
	engine := newInspectEngine(repo)
	for _, target := range []string{"/api/images/inspect", "/api/images/inspect?id=", "/api/images/inspect?id=%20%20"} {
		rec := httptest.NewRecorder()
		engine.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, target, nil))
		if rec.Code != http.StatusBadRequest {
			t.Errorf("target %q returned %d body=%s", target, rec.Code, rec.Body.String())
		}
	}
	if repo.calls != 0 {
		t.Fatalf("invalid requests hit Docker %d times", repo.calls)
	}
}

func TestImageInspectReturnsDetail(t *testing.T) {
	repo := &inspectDocker{
		inspect: types.ImageInspect{
			ID:           "sha256:abc",
			RepoTags:     []string{"app:v1"},
			Created:      "2024-01-02T03:04:05Z",
			Size:         2048,
			Config:       &container.Config{Env: []string{"K=V"}, ExposedPorts: nat.PortSet{"443/tcp": {}, "80/tcp": {}}},
			Architecture: "arm64",
			Os:           "linux",
		},
		history: []image.HistoryResponseItem{
			{ID: "<missing>", Size: 0, Created: 10, CreatedBy: "CMD [\"run\"]"},
			{ID: "sha256:layer", Size: 512, Created: 11, CreatedBy: "RUN make"},
		},
	}
	engine := newInspectEngine(repo)
	rec := httptest.NewRecorder()
	engine.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/images/inspect?id=app:v1", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
	}

	var got map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if got["id"] != "sha256:abc" || got["os"] != "linux" || got["architecture"] != "arm64" {
		t.Fatalf("unexpected detail: %v", got)
	}
	ports := got["exposedPorts"].([]any)
	if len(ports) != 2 || ports[0] != "443/tcp" || ports[1] != "80/tcp" {
		t.Fatalf("exposedPorts=%v", ports)
	}
	layers := got["layers"].([]any)
	if len(layers) != 2 || layers[0].(map[string]any)["emptyLayer"] != true || layers[1].(map[string]any)["emptyLayer"] != false {
		t.Fatalf("layers=%v", layers)
	}
}

func TestImageInspectMapsNotFoundAndDockerErrors(t *testing.T) {
	repo := &inspectDocker{inspectErr: errdefs.NotFound(errors.New("No such image: missing"))}
	rec := httptest.NewRecorder()
	newInspectEngine(repo).ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/images/inspect?id=missing", nil))
	if rec.Code != http.StatusNotFound || !strings.Contains(rec.Body.String(), "No such image") {
		t.Fatalf("not-found status=%d body=%s", rec.Code, rec.Body.String())
	}

	repo = &inspectDocker{inspectErr: errors.New("daemon unavailable")}
	rec = httptest.NewRecorder()
	newInspectEngine(repo).ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/images/inspect?id=broken", nil))
	if rec.Code != http.StatusInternalServerError || !strings.Contains(rec.Body.String(), "daemon unavailable") {
		t.Fatalf("error status=%d body=%s", rec.Code, rec.Body.String())
	}

	repo = &inspectDocker{historyErr: errors.New("history unavailable")}
	rec = httptest.NewRecorder()
	newInspectEngine(repo).ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/images/inspect?id=broken", nil))
	if rec.Code != http.StatusInternalServerError || !strings.Contains(rec.Body.String(), "history unavailable") {
		t.Fatalf("history error status=%d body=%s", rec.Code, rec.Body.String())
	}
}
