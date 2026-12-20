package container

import (
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/docker/docker/api/types"
	"github.com/docker/docker/api/types/container"
	"github.com/docker/docker/api/types/network"
	"github.com/docker/go-connections/nat"
	"github.com/gin-gonic/gin"

	"rabbit-panel/config"
	cacherepo "rabbit-panel/repository/cache"
	dockerrepo "rabbit-panel/repository/docker"
)

type labelsDocker struct {
	dockerrepo.Repository
	config *container.Config
	host   *container.HostConfig
}

func (*labelsDocker) ImageInspectWithRaw(context.Context, string) (types.ImageInspect, []byte, error) {
	return types.ImageInspect{}, nil, nil
}
func (d *labelsDocker) ContainerCreate(_ context.Context, cfg *container.Config, host *container.HostConfig, _ *network.NetworkingConfig, _ interface{}, _ string) (container.CreateResponse, error) {
	d.config, d.host = cfg, host
	return container.CreateResponse{ID: "container-id"}, nil
}
func (*labelsDocker) ContainerStart(context.Context, string, container.StartOptions) error {
	return nil
}

func TestHandleContainerRunForwardsLabels(t *testing.T) {
	gin.SetMode(gin.TestMode)
	docker := &labelsDocker{}
	app := &config.App{DockerRepo: docker, CacheRepo: cacherepo.New()}
	r := &handlers{app: app}
	engine := gin.New()
	engine.POST("/api/containers/run", r.handleContainerRun)
	req := httptest.NewRequest(http.MethodPost, "/api/containers/run", bytes.NewBufferString(`{"image":"alpine","labels":{"tier":"api","owner":"test"}}`))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	engine.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", rec.Code, rec.Body.String())
	}
	if docker.config == nil || docker.config.Labels["tier"] != "api" || docker.config.Labels["owner"] != "test" {
		t.Fatalf("labels not forwarded: %#v", docker.config)
	}
}

func TestHandleContainerRunPreservesPortProtocols(t *testing.T) {
	gin.SetMode(gin.TestMode)
	docker := &labelsDocker{}
	r := &handlers{app: &config.App{DockerRepo: docker, CacheRepo: cacherepo.New()}}
	engine := gin.New()
	engine.POST("/api/containers/run", r.handleContainerRun)
	engine.POST("/api/containers/run/stream", r.handleContainerRunStream)
	for _, path := range []string{"/api/containers/run", "/api/containers/run/stream"} {
		t.Run(path, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodPost, path, bytes.NewBufferString(`{"image":"alpine","ports":[{"host":"8080","container":"80/udp"},{"host":"8081","container":"80"},{"host":"8082","container":"80/sctp"}]}`))
			req.Header.Set("Content-Type", "application/json")
			rec := httptest.NewRecorder()
			engine.ServeHTTP(rec, req)
			if rec.Code != http.StatusOK || docker.host == nil {
				t.Fatalf("expected 200, got %d: %s", rec.Code, rec.Body.String())
			}
			want := map[nat.Port]string{"80/udp": "8080", "80/tcp": "8081", "80/sctp": "8082"}
			for port, host := range want {
				bindings := docker.host.PortBindings[port]
				if len(bindings) != 1 || bindings[0].HostPort != host {
					t.Fatalf("unexpected bindings: %#v", docker.host.PortBindings)
				}
			}
			if len(docker.host.PortBindings) != len(want) || len(docker.config.ExposedPorts) != len(want) {
				t.Fatalf("unexpected ports: %#v %#v", docker.host.PortBindings, docker.config.ExposedPorts)
			}
		})
	}
}

func TestHandleContainerRunRejectsMalformedPortBeforeDocker(t *testing.T) {
	gin.SetMode(gin.TestMode)
	r := &handlers{app: &config.App{}}
	engine := gin.New()
	engine.POST("/api/containers/run", r.handleContainerRun)
	req := httptest.NewRequest(http.MethodPost, "/api/containers/run", bytes.NewBufferString(`{"image":"alpine","ports":[{"host":"8080","container":"80/udp/tcp"}]}`))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	engine.ServeHTTP(rec, req)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400, got %d: %s", rec.Code, rec.Body.String())
	}
}
