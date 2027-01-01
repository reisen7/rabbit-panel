package node

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"testing/synctest"
	"time"

	"github.com/docker/docker/api/types"
	"github.com/gin-gonic/gin"

	"rabbit-panel/config"
	"rabbit-panel/middleware"
	containermodel "rabbit-panel/model/container"
	model "rabbit-panel/model/node"
	cacherepo "rabbit-panel/repository/cache"
	dockerrepo "rabbit-panel/repository/docker"
	containers "rabbit-panel/service/container"
	nodes "rabbit-panel/service/node"
)

type portDocker struct {
	dockerrepo.Repository
	containers []types.Container
}

func (d *portDocker) ContainerList(context.Context, types.ContainerListOptions) ([]types.Container, error) {
	return d.containers, nil
}

type allPortsResponse struct {
	Ports []containermodel.NodePortMapping `json:"ports"`
	Nodes []containerNodeMetadata          `json:"nodes"`
}

func readAllPorts(t *testing.T, app *config.App) allPortsResponse {
	t.Helper()
	engine := gin.New()
	RegisterManagement(engine.Group("/api"), app)
	rec := httptest.NewRecorder()
	engine.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/containers/all/ports", nil))
	var result allPortsResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &result); rec.Code != http.StatusOK || err != nil {
		t.Fatalf("status=%d decode error=%v body=%s", rec.Code, err, rec.Body)
	}
	return result
}

func TestAllPortsAggregatesMasterAndWorkerWithAuthoritativeNodeIdentity(t *testing.T) {
	t.Setenv("NODE_ALLOW_LOOPBACK", "true")
	gin.SetMode(gin.TestMode)
	worker := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/containers/ports" || r.Header.Get("X-Node-ID") != "master" ||
			!middleware.ValidateNodeRequestToken("master", r.Header.Get("X-Node-Token"), "node-secret", http.MethodGet, "/api/containers/ports", "") {
			t.Errorf("unexpected worker request path=%s headers=%v", r.URL.Path, r.Header)
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		_ = json.NewEncoder(w).Encode(gin.H{"ports": []containermodel.NodePortMapping{{
			NodeID: "spoofed-node", NodeName: "Victim",
			ContainerID: "worker123456", ContainerName: "api", HostIP: "0.0.0.0",
			HostPort: 8080, ContainerPort: 80, Protocol: "tcp", Public: true,
		}}})
	}))
	defer worker.Close()

	docker := &portDocker{containers: []types.Container{
		{
			ID:    "local1234567",
			Names: []string{"/web"},
			Ports: []types.Port{{IP: "0.0.0.0", PublicPort: 9000, PrivatePort: 90, Type: "tcp"}},
		},
	}}
	cache := cacherepo.New()
	topology := nodes.New(docker, cache, model.ModeMaster, "node-secret", "local", "127.0.0.1", "3958")
	topology.RegisterNode(&model.NodeInfo{ID: "worker-a", Name: "Alpha", Mode: model.ModeWorker, Address: worker.URL})
	app := &config.App{NodeService: topology, NodeSecret: "node-secret", ContainerService: containers.New(docker, cache)}

	got := readAllPorts(t, app)
	if len(got.Ports) != 2 || len(got.Nodes) != 2 {
		t.Fatalf("response=%+v", got)
	}
	workerPort, localPort := got.Ports[0], got.Ports[1]
	// Sorted by HostPort: worker 8080 before local 9000.
	if workerPort.HostPort != 8080 || workerPort.NodeID != "worker-a" || workerPort.NodeName != "Alpha" {
		t.Fatalf("worker identity was not authorized by Master: %+v", workerPort)
	}
	if localPort.HostPort != 9000 || localPort.NodeID != "local" || localPort.NodeName != "master" {
		t.Fatalf("local port=%+v", localPort)
	}
	if got.Nodes[0].NodeID != "local" || got.Nodes[1].NodeID != "worker-a" {
		t.Fatalf("nodes=%+v", got.Nodes)
	}
}

func TestAllPortsCountsDistinctContainers(t *testing.T) {
	gin.SetMode(gin.TestMode)
	docker := &portDocker{containers: []types.Container{
		{
			ID:    "container001",
			Names: []string{"/web"},
			Ports: []types.Port{
				{IP: "0.0.0.0", PublicPort: 8001, PrivatePort: 80, Type: "tcp"},
				{IP: "0.0.0.0", PublicPort: 8002, PrivatePort: 443, Type: "tcp"},
			},
		},
		{
			ID:    "container002",
			Names: []string{"/api"},
			Ports: []types.Port{{IP: "0.0.0.0", PublicPort: 8003, PrivatePort: 3000, Type: "tcp"}},
		},
	}}
	cache := cacherepo.New()
	topology := nodes.New(docker, cache, model.ModeMaster, "node-secret", "local", "127.0.0.1", "3958")
	app := &config.App{NodeService: topology, NodeSecret: "node-secret", ContainerService: containers.New(docker, cache)}

	got := readAllPorts(t, app)
	if len(got.Ports) != 3 || len(got.Nodes) != 1 {
		t.Fatalf("response=%+v", got)
	}
	if got.Nodes[0].ContainerCount != 2 {
		t.Fatalf("container_count=%d, want 2 distinct containers", got.Nodes[0].ContainerCount)
	}
}

func TestAllPortsDegradesWhenWorkerReturns404(t *testing.T) {
	t.Setenv("NODE_ALLOW_LOOPBACK", "true")
	gin.SetMode(gin.TestMode)
	missing := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, "not found", http.StatusNotFound)
	}))
	defer missing.Close()

	docker := &portDocker{containers: []types.Container{
		{ID: "local1234567", Names: []string{"/web"}, Ports: []types.Port{{IP: "0.0.0.0", PublicPort: 8000, PrivatePort: 80, Type: "tcp"}}},
	}}
	cache := cacherepo.New()
	topology := nodes.New(docker, cache, model.ModeMaster, "node-secret", "local", "127.0.0.1", "3958")
	topology.RegisterNode(&model.NodeInfo{ID: "worker-old", Name: "Old", Mode: model.ModeWorker, Address: missing.URL})
	app := &config.App{NodeService: topology, NodeSecret: "node-secret", ContainerService: containers.New(docker, cache)}

	got := readAllPorts(t, app)
	if len(got.Ports) != 1 || got.Ports[0].NodeID != "local" || len(got.Nodes) != 2 {
		t.Fatalf("response=%+v", got)
	}
	if got.Nodes[1].NodeID != "worker-old" || got.Nodes[1].Error != "worker returned 404 Not Found" {
		t.Fatalf("worker metadata=%+v", got.Nodes[1])
	}
}

func TestAllPortsDegradesWhenWorkerOffline(t *testing.T) {
	gin.SetMode(gin.TestMode)
	synctest.Test(t, func(t *testing.T) {
		docker := &portDocker{}
		cache := cacherepo.New()
		topology := nodes.New(docker, cache, model.ModeMaster, "node-secret", "local", "127.0.0.1", "3958")
		topology.RegisterNode(&model.NodeInfo{ID: "worker-offline", Name: "Gone", Mode: model.ModeWorker})
		time.Sleep(31 * time.Second)
		app := &config.App{NodeService: topology, NodeSecret: "node-secret", ContainerService: containers.New(docker, cache)}

		got := readAllPorts(t, app)
		if got.Ports == nil || len(got.Ports) != 0 || len(got.Nodes) != 2 {
			t.Fatalf("response=%+v", got)
		}
		if got.Nodes[1].NodeID != "worker-offline" || got.Nodes[1].Status != model.NodeStatusOffline || got.Nodes[1].Error != "node is offline" {
			t.Fatalf("offline metadata=%+v", got.Nodes[1])
		}
	})
}

func TestContainerPortsProxyPaths(t *testing.T) {
	if !isNodeProxyPath("/api/containers/ports") {
		t.Fatal("/api/containers/ports must be proxied to workers")
	}
	if isNodeProxyPath("/api/containers/all/ports") {
		t.Fatal("/api/containers/all/ports must stay on master")
	}
}
