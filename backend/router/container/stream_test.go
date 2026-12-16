package container

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/docker/docker/api/types"
	"github.com/docker/docker/api/types/container"
	"github.com/docker/docker/api/types/network"
	"github.com/gin-gonic/gin"

	"rabbit-panel/config"
	cacherepo "rabbit-panel/repository/cache"
	dockerrepo "rabbit-panel/repository/docker"
	filerepo "rabbit-panel/repository/file"
	"rabbit-panel/service/docker"
)

type trackingReadCloser struct {
	io.Reader
	closed atomic.Bool
}

func (r *trackingReadCloser) Close() error {
	r.closed.Store(true)
	return nil
}

type pullTestDocker struct {
	dockerrepo.Repository
	pullBody *trackingReadCloser
}

func (d *pullTestDocker) ImageInspectWithRaw(context.Context, string) (types.ImageInspect, []byte, error) {
	return types.ImageInspect{}, nil, errors.New("not found")
}

func (d *pullTestDocker) ImagePull(context.Context, string, types.ImagePullOptions) (io.ReadCloser, error) {
	return d.pullBody, nil
}

func (d *pullTestDocker) ContainerCreate(context.Context, *container.Config, *container.HostConfig, *network.NetworkingConfig, interface{}, string) (container.CreateResponse, error) {
	return container.CreateResponse{ID: "abcdef1234567890"}, nil
}

func (d *pullTestDocker) ContainerStart(context.Context, string, container.StartOptions) error {
	return nil
}

func TestHandleContainerRunClosesPullReader(t *testing.T) {
	gin.SetMode(gin.TestMode)
	t.Chdir(t.TempDir())

	body := &trackingReadCloser{Reader: strings.NewReader(`{"status":"Status: Image is up to date for alpine:latest"}`)}
	app := &config.App{
		DockerRepo:      &pullTestDocker{pullBody: body},
		CacheRepo:       cacherepo.New(),
		RegistryService: docker.NewRegistryService(filerepo.New()),
	}
	r := &handlers{app: app}
	engine := gin.New()
	engine.POST("/api/containers/run", r.handleContainerRun)

	req := httptest.NewRequest(http.MethodPost, "/api/containers/run", bytes.NewBufferString(`{"image":"alpine:latest"}`))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	engine.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", rec.Code, rec.Body.String())
	}
	if !body.closed.Load() {
		t.Fatal("handleContainerRun leaked ImagePull ReadCloser without calling Close()")
	}
}

func TestHandleContainerRunStreamClosesReaderAndStopsOnBadJSON(t *testing.T) {
	gin.SetMode(gin.TestMode)
	t.Chdir(t.TempDir())

	// 畸形 JSON 流：修复前会导致 decoder.Decode 无限循环 100% CPU 且永远不返回
	body := &trackingReadCloser{Reader: strings.NewReader("{{{not-json")}
	app := &config.App{
		DockerRepo:      &pullTestDocker{pullBody: body},
		CacheRepo:       cacherepo.New(),
		RegistryService: docker.NewRegistryService(filerepo.New()),
	}
	r := &handlers{app: app}
	engine := gin.New()
	engine.POST("/api/containers/run/stream", r.handleContainerRunStream)

	done := make(chan *httptest.ResponseRecorder, 1)
	go func() {
		req := httptest.NewRequest(http.MethodPost, "/api/containers/run/stream", bytes.NewBufferString(`{"image":"alpine:latest"}`))
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		engine.ServeHTTP(rec, req)
		done <- rec
	}()

	select {
	case rec := <-done:
		if !body.closed.Load() {
			t.Fatal("handleContainerRunStream leaked ImagePull ReadCloser")
		}
		if !strings.Contains(rec.Body.String(), `"type":"error"`) {
			t.Fatalf("expected SSE error event on malformed pull stream, got: %s", rec.Body.String())
		}
	case <-time.After(2 * time.Second):
		t.Fatal("handleContainerRunStream hung (infinite decode loop)")
	}
}

func TestContainerRunStopsOnDockerPullError(t *testing.T) {
	gin.SetMode(gin.TestMode)
	t.Chdir(t.TempDir())
	for _, path := range []string{"/run", "/run/stream"} {
		t.Run(path, func(t *testing.T) {
			body := &trackingReadCloser{Reader: strings.NewReader("{\"status\":\"Pulling\"}\n{\"errorDetail\":{\"message\":\"missing layer\"}}")}
			app := &config.App{DockerRepo: &pullTestDocker{pullBody: body}, CacheRepo: cacherepo.New(), RegistryService: docker.NewRegistryService(filerepo.New())}
			r := &handlers{app: app}
			engine := gin.New()
			engine.POST("/run", r.handleContainerRun)
			engine.POST("/run/stream", r.handleContainerRunStream)
			req := httptest.NewRequest(http.MethodPost, path, strings.NewReader("{\"image\":\"alpine:latest\"}"))
			req.Header.Set("Content-Type", "application/json")
			rec := httptest.NewRecorder()
			engine.ServeHTTP(rec, req)
			if !body.closed.Load() || !strings.Contains(rec.Body.String(), "missing layer") || strings.Contains(rec.Body.String(), "success") {
				t.Fatalf("closed=%v body=%s", body.closed.Load(), rec.Body.String())
			}
		})
	}
}
