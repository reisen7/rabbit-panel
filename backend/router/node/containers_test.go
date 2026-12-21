package node_test

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"github.com/docker/docker/api/types"
	"github.com/gin-gonic/gin"
	"rabbit-panel/config"
	model "rabbit-panel/model/node"
	cacherepo "rabbit-panel/repository/cache"
	dockerrepo "rabbit-panel/repository/docker"
	"rabbit-panel/router/node"
	containers "rabbit-panel/service/container"
	nodes "rabbit-panel/service/node"
)

type aggregateDocker struct {
	dockerrepo.Repository
	calls   atomic.Int32
	listErr error
}

func (d *aggregateDocker) ContainerList(context.Context, types.ContainerListOptions) ([]types.Container, error) {
	d.calls.Add(1)
	if d.listErr != nil {
		return nil, d.listErr
	}
	return []types.Container{{ID: "abc123456789", Names: []string{"/local-app"}}}, nil
}

func TestAllContainersRecordsDockerFailureOnlyForLiveRequest(t *testing.T) {
	gin.SetMode(gin.TestMode)
	for _, tc := range []struct {
		name          string
		listErr       error
		cancelRequest bool
		wantHealthy   bool
	}{
		{"request canceled before Docker returns a non-context error", errors.New("socket read stopped"), true, true},
		{"Docker returns wrapped cancellation with a live request", fmt.Errorf("Docker: %w", context.Canceled), false, true},
		{"Docker daemon error on a live request", errors.New("Docker daemon unavailable"), false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dr := &aggregateDocker{}
			cr := cacherepo.New()
			app := &config.App{NodeService: nodes.New(dr, cr, model.ModeMaster, "", "local", "", "3958"), ContainerService: containers.New(dr, cr)}
			engine := gin.New()
			node.RegisterManagement(engine.Group("/api"), app)

			dr.listErr = tc.listErr
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			if tc.cancelRequest {
				cancel()
			}
			rec := httptest.NewRecorder()
			engine.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/containers/all", nil).WithContext(ctx))
			local, _ := app.NodeService.GetNode("local")
			if rec.Code != http.StatusInternalServerError || local.IsDockerHealthy() != tc.wantHealthy {
				t.Fatalf("status=%d body=%s local=%+v", rec.Code, rec.Body, local)
			}
			if tc.wantHealthy && local.DockerError != "" || !tc.wantHealthy && local.DockerError != tc.listErr.Error() {
				t.Fatalf("Docker error = %q", local.DockerError)
			}
		})
	}
}
func TestAllContainersQueriesLocalDockerOnlyOnce(t *testing.T) {
	gin.SetMode(gin.TestMode)
	dr := &aggregateDocker{}
	cr := cacherepo.New()
	app := &config.App{NodeService: nodes.New(dr, cr, model.ModeMaster, "", "local", "", "3958"), ContainerService: containers.New(dr, cr)}
	dr.calls.Store(0)
	engine := gin.New()
	node.RegisterManagement(engine.Group("/api"), app)
	rec := httptest.NewRecorder()
	engine.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/containers/all", nil))
	if rec.Code != http.StatusOK || dr.calls.Load() != 1 {
		t.Fatalf("status=%d body=%s calls=%d", rec.Code, rec.Body, dr.calls.Load())
	}
	local, _ := app.NodeService.GetNode("local")
	if local.Containers != 1 || !local.IsDockerHealthy() {
		t.Fatalf("local=%+v", local)
	}
}
