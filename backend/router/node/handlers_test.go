package node_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/docker/docker/api/types"
	dockercontainer "github.com/docker/docker/api/types/container"
	"github.com/docker/docker/api/types/network"
	"github.com/gin-gonic/gin"

	"rabbit-panel/config"
	"rabbit-panel/middleware"
	containermodel "rabbit-panel/model/container"
	model "rabbit-panel/model/node"
	cacherepo "rabbit-panel/repository/cache"
	dockerrepo "rabbit-panel/repository/docker"
	nodrouter "rabbit-panel/router/node"
	"rabbit-panel/service/container"
	nodes "rabbit-panel/service/node"
)

type aggregationDocker struct {
	dockerrepo.Repository
	containers []types.Container
}

func (d *aggregationDocker) ContainerList(context.Context, types.ContainerListOptions) ([]types.Container, error) {
	return d.containers, nil
}

func TestHandleNodeHeartbeat_UnregisteredReturns404(t *testing.T) {
	gin.SetMode(gin.TestMode)
	ns := nodes.New(&proxyTestDocker{}, cacherepo.New(), model.ModeMaster, "secret", "master:3958", "0.0.0.0", "3958")
	app := &config.App{NodeService: ns}
	engine := gin.New()
	nodrouter.RegisterWorkerAPI(engine.Group("/api"), app)
	req := httptest.NewRequest(http.MethodPost, "/api/nodes/heartbeat", strings.NewReader(`{"node_id":"worker-ghost:3958","cpu":10,"memory":20,"disk":30,"containers":1}`))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	engine.ServeHTTP(rec, req)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("expected 404 for unregistered worker heartbeat, got %d: %s", rec.Code, rec.Body.String())
	}
}

func TestHandleAllContainersAggregatesWorkersAndSkipsFailures(t *testing.T) {
	t.Setenv("NODE_ALLOW_LOOPBACK", "true")
	gin.SetMode(gin.TestMode)
	worker := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-Node-ID") != "master" || !middleware.ValidateNodeRequestToken("master", r.Header.Get("X-Node-Token"), "node-secret", http.MethodGet, "/api/containers", "") {
			t.Errorf("missing node authentication headers")
		}
		_ = json.NewEncoder(w).Encode([]containermodel.ContainerInfo{{ID: "worker-z", Name: "z"}, {ID: "worker-b", Name: "a"}, {ID: "worker-a", Name: "a"}})
	}))
	defer worker.Close()
	failing := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { http.Error(w, "failed", http.StatusInternalServerError) }))
	defer failing.Close()

	cache := cacherepo.New()
	cache.SetContainers([]containermodel.ContainerInfo{{ID: "stale", Name: "stale"}})
	docker := &aggregationDocker{containers: []types.Container{
		{ID: "local-z00000", Names: []string{"/z"}},
		{ID: "local-b00000", Names: []string{"/a"}},
		{ID: "local-a00000", Names: []string{"/a"}},
	}}
	ns := nodes.New(docker, cache, model.ModeMaster, "node-secret", "master", "127.0.0.1", "3958")
	ns.RegisterNode(&model.NodeInfo{ID: "worker-online", Name: "Online", Mode: model.ModeWorker, Status: model.NodeStatusOnline, Address: worker.URL})
	ns.RegisterNode(&model.NodeInfo{ID: "worker-failing", Name: "Failing", Mode: model.ModeWorker, Status: model.NodeStatusOnline, Address: failing.URL})
	oversized := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`[{"id":"must-not-appear"}]` + strings.Repeat(" ", 16<<20)))
	}))
	defer oversized.Close()
	ns.RegisterNode(&model.NodeInfo{ID: "worker-oversized", Mode: model.ModeWorker, Address: oversized.URL})
	second := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`[{"id":"second-worker"}]`))
	}))
	defer second.Close()
	ns.RegisterNode(&model.NodeInfo{ID: "worker-z", Name: "A", Mode: model.ModeWorker, Address: second.URL})
	app := &config.App{NodeService: ns, NodeSecret: "node-secret", ContainerService: container.New(docker, cache)}
	engine := gin.New()
	nodrouter.RegisterManagement(engine.Group("/api"), app)
	rec := httptest.NewRecorder()
	engine.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/containers/all", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", rec.Code, rec.Body.String())
	}
	var got []struct {
		ID       string `json:"id"`
		NodeID   string `json:"node_id"`
		NodeName string `json:"node_name"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	var ids, nodeIDs []string
	for _, item := range got {
		ids = append(ids, item.ID)
		nodeIDs = append(nodeIDs, item.NodeID)
	}
	wantIDs := []string{"local-a00000", "local-b00000", "local-z00000", "worker-a", "worker-b", "worker-z", "second-worker"}
	wantNodes := []string{"master", "master", "master", "worker-online", "worker-online", "worker-online", "worker-z"}
	if !reflect.DeepEqual(ids, wantIDs) || !reflect.DeepEqual(nodeIDs, wantNodes) {
		t.Fatalf("unexpected aggregation: %#v", got)
	}
}

func TestHandleAllContainersReturnsEmptyArray(t *testing.T) {
	gin.SetMode(gin.TestMode)
	cache := cacherepo.New()
	docker := &aggregationDocker{}
	ns := nodes.New(docker, cache, model.ModeMaster, "secret", "master", "", "")
	engine := gin.New()
	nodrouter.RegisterManagement(engine.Group("/api"), &config.App{NodeService: ns, ContainerService: container.New(docker, cache)})
	rec := httptest.NewRecorder()
	engine.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/containers/all", nil))
	if rec.Code != http.StatusOK || rec.Body.String() != "[]" {
		t.Fatalf("expected empty array, got %d: %s", rec.Code, rec.Body.String())
	}
}

type scheduleFailureDocker struct{ dockerrepo.Repository }

func (*scheduleFailureDocker) ImageInspectWithRaw(context.Context, string) (types.ImageInspect, []byte, error) {
	return types.ImageInspect{}, nil, nil
}
func (*scheduleFailureDocker) ContainerCreate(context.Context, *dockercontainer.Config, *dockercontainer.HostConfig, *network.NetworkingConfig, interface{}, string) (dockercontainer.CreateResponse, error) {
	return dockercontainer.CreateResponse{}, errors.New("Docker creation failure")
}

func TestHandleContainerScheduleErrorStatus(t *testing.T) {
	gin.SetMode(gin.TestMode)
	synctest.Test(t, func(t *testing.T) {
		docker := &scheduleFailureDocker{}
		// Avoid real system sampling: register a local target on a worker-mode
		// service and let the fake clock expire only the remote heartbeat.
		ns := nodes.New(docker, nil, model.ModeWorker, "secret", "master", "", "")
		ns.RegisterNode(&model.NodeInfo{ID: "master", Mode: model.ModeMaster})
		ns.RegisterNode(&model.NodeInfo{ID: "offline", Mode: model.ModeWorker})
		time.Sleep(31 * time.Second)
		engine := gin.New()
		nodrouter.RegisterManagement(engine.Group("/api"), &config.App{Scheduler: nodes.NewScheduler(ns, docker, "secret", nil)})
		for _, tt := range []struct {
			name, body string
			want       int
		}{
			{"empty image", `{"image":"  "}`, 400},
			{"malformed port", `{"image":"alpine","ports":{"web":"80:90:bad"}}`, 400},
			{"unknown node", `{"image":"alpine","node_id":"unknown"}`, 404},
			{"offline node", `{"image":"alpine","node_id":"offline"}`, 409},
			{"no match", `{"image":"alpine","constraints":{"gpu":"yes"}}`, 503},
			{"runtime error", `{"image":"alpine","node_id":"master"}`, 500},
		} {
			req := httptest.NewRequest(http.MethodPost, "/api/containers/schedule", strings.NewReader(tt.body))
			req.Header.Set("Content-Type", "application/json")
			rec := httptest.NewRecorder()
			engine.ServeHTTP(rec, req)
			if rec.Code != tt.want {
				t.Errorf("%s: got %d want %d: %s", tt.name, rec.Code, tt.want, rec.Body.String())
			}
		}
	})
}
