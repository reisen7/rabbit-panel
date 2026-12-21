package node_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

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

type aggregateResponse struct {
	Containers []struct {
		ID     string `json:"id"`
		NodeID string `json:"node_id"`
	} `json:"containers"`
	Nodes []struct {
		ID             string `json:"node_id"`
		Name           string `json:"node_name"`
		Mode           string `json:"mode"`
		Status         string `json:"status"`
		DockerHealthy  bool   `json:"docker_healthy"`
		DockerError    string `json:"docker_error"`
		Error          string `json:"error"`
		ContainerCount int    `json:"container_count"`
	} `json:"nodes"`
}

func readAggregate(t *testing.T, app *config.App) aggregateResponse {
	t.Helper()
	engine := gin.New()
	node.RegisterManagement(engine.Group("/api"), app)
	rec := httptest.NewRecorder()
	engine.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/containers/all?with_meta=1", nil))
	var result aggregateResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &result); rec.Code != http.StatusOK || err != nil {
		t.Fatalf("status=%d decode error=%v body=%s", rec.Code, err, rec.Body)
	}
	return result
}

func TestAllContainersMetadataIncludesWorkerListFailureAndDockerFailure(t *testing.T) {
	t.Setenv("NODE_ALLOW_LOOPBACK", "true")
	gin.SetMode(gin.TestMode)
	var failures atomic.Int32
	failing := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		failures.Add(1)
		http.Error(w, "failed", http.StatusBadGateway)
	}))
	t.Cleanup(failing.Close)
	docker := &aggregateDocker{}
	cache := cacherepo.New()
	topology := nodes.New(docker, cache, model.ModeMaster, "", "local", "", "3958")
	topology.RegisterNode(&model.NodeInfo{ID: "broken", Name: "Bad Docker", Mode: model.ModeWorker,
		DockerHealthy: new(bool), DockerError: "socket unavailable", Address: failing.URL})
	topology.RegisterNode(&model.NodeInfo{ID: "failing", Name: "Failed list", Mode: model.ModeWorker, Address: failing.URL})
	docker.calls.Store(0)

	got := readAggregate(t, &config.App{NodeService: topology, ContainerService: containers.New(docker, cache)})
	if len(got.Nodes) != 3 || len(got.Containers) != 1 || got.Containers[0].NodeID != "local" ||
		docker.calls.Load() != 1 || failures.Load() != 1 {
		t.Fatalf("response=%+v docker calls=%d worker calls=%d", got, docker.calls.Load(), failures.Load())
	}
	local, broken, failingNode := got.Nodes[0], got.Nodes[1], got.Nodes[2]
	if local.Mode != model.ModeMaster || local.Status != model.NodeStatusOnline || !local.DockerHealthy || local.ContainerCount != 1 {
		t.Fatalf("local: %+v", local)
	}
	if broken.Name != "Bad Docker" || broken.DockerHealthy || broken.DockerError != "socket unavailable" || broken.ContainerCount != 0 {
		t.Fatalf("broken worker: %+v", broken)
	}
	if failingNode.Status != model.NodeStatusOnline || !failingNode.DockerHealthy || failingNode.Error != "worker returned 502 Bad Gateway" || failingNode.ContainerCount != 0 {
		t.Fatalf("failing worker: %+v", failingNode)
	}
}

func TestAllContainersMetadataIncludesOfflineWorkerAndLocalDockerFailure(t *testing.T) {
	gin.SetMode(gin.TestMode)
	synctest.Test(t, func(t *testing.T) {
		docker := &aggregateDocker{}
		cache := cacherepo.New()
		topology := nodes.New(docker, cache, model.ModeMaster, "", "local", "", "3958")
		topology.RegisterNode(&model.NodeInfo{ID: "offline", Name: "No heartbeat", Mode: model.ModeWorker})
		time.Sleep(31 * time.Second)
		docker.listErr = errors.New("daemon unavailable")
		docker.calls.Store(0)
		got := readAggregate(t, &config.App{NodeService: topology, ContainerService: containers.New(docker, cache)})
		if len(got.Nodes) != 2 || got.Containers == nil || len(got.Containers) != 0 || docker.calls.Load() != 1 {
			t.Fatalf("response=%+v docker calls=%d", got, docker.calls.Load())
		}
		if local := got.Nodes[0]; local.DockerHealthy || local.DockerError != "daemon unavailable" || local.Status != model.NodeStatusOnline {
			t.Fatalf("local: %+v", local)
		}
		if offline := got.Nodes[1]; offline.Status != model.NodeStatusOffline || offline.Error != "node is offline" || offline.ContainerCount != 0 {
			t.Fatalf("offline worker: %+v", offline)
		}
	})
}
