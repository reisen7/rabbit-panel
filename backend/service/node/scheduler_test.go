package node

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"

	"github.com/docker/docker/api/types"
	"github.com/docker/docker/api/types/container"
	"github.com/docker/docker/api/types/network"
	"github.com/docker/go-connections/nat"

	"rabbit-panel/middleware"
	model "rabbit-panel/model/node"
	cacherepo "rabbit-panel/repository/cache"
	dockerrepo "rabbit-panel/repository/docker"
)

type schedulerDocker struct {
	dockerrepo.Repository
	config *container.Config
	host   *container.HostConfig
	image  string
	name   string
}

func (*schedulerDocker) ContainerList(context.Context, types.ContainerListOptions) ([]types.Container, error) {
	return nil, nil
}
func (d *schedulerDocker) ImageInspectWithRaw(_ context.Context, image string) (types.ImageInspect, []byte, error) {
	d.image = image
	return types.ImageInspect{}, nil, nil
}
func (d *schedulerDocker) ContainerCreate(_ context.Context, config *container.Config, host *container.HostConfig, _ *network.NetworkingConfig, _ interface{}, name string) (container.CreateResponse, error) {
	d.config, d.host, d.name = config, host, name
	return container.CreateResponse{ID: "short-id"}, nil
}
func (*schedulerDocker) ContainerStart(context.Context, string, container.StartOptions) error {
	return nil
}

func TestScheduleContainerLocalAppliesConfigAndShortID(t *testing.T) {
	docker := &schedulerDocker{}
	service := New(docker, cacherepo.New(), model.ModeMaster, "secret", "master", "127.0.0.1", "3958")
	scheduler := NewScheduler(service, docker, "secret", nil)
	response, err := scheduler.ScheduleContainer(context.Background(), &model.ScheduleRequest{
		Image: "  alpine  ", Name: " demo ", NodeID: "master",
		Env: map[string]string{" Z ": "last", "A": "B", "": "drop", "   ": "drop"}, Labels: map[string]string{"tier": "api"},
		Ports: map[string]string{"8080": "80", "other": "9000:90"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if response.Container["id"] != "short-id" || docker.config.Labels["tier"] != "api" {
		t.Fatalf("unexpected response/config: %#v %#v", response.Container, docker.config)
	}
	if docker.image != "alpine" || docker.config.Image != "alpine" || docker.name != "demo" || response.Container["name"] != "demo" {
		t.Fatalf("not normalized: image=%q config=%q name=%q response=%#v", docker.image, docker.config.Image, docker.name, response)
	}
	if !reflect.DeepEqual(docker.config.Env, []string{"A=B", "Z=last"}) {
		t.Fatalf("env not forwarded: %#v", docker.config.Env)
	}
	if len(docker.host.PortBindings) != 2 || docker.host.PortBindings[nat.Port("80/tcp")][0].HostPort != "8080" {
		t.Fatalf("ports not forwarded: %#v", docker.host.PortBindings)
	}
}

func TestScheduleContainerRejectsInvalidImageAndOfflineNode(t *testing.T) {
	docker := &schedulerDocker{}
	service := New(docker, cacherepo.New(), model.ModeMaster, "secret", "master", "127.0.0.1", "3958")
	scheduler := NewScheduler(service, docker, "secret", nil)
	if _, err := scheduler.ScheduleContainer(context.Background(), &model.ScheduleRequest{}); err == nil {
		t.Fatal("expected empty image validation error")
	} else {
		var validation *ScheduleValidationError
		if !errors.As(err, &validation) {
			t.Fatalf("expected validation error, got %T", err)
		}
	}
	service.RegisterNode(&model.NodeInfo{ID: "offline", Name: "Offline", Mode: model.ModeWorker, Status: model.NodeStatusOffline})
	service.mu.Lock()
	service.nodes["offline"].Status = model.NodeStatusOffline
	service.mu.Unlock()
	if _, err := scheduler.ScheduleContainer(context.Background(), &model.ScheduleRequest{Image: "alpine", NodeID: "offline"}); !errors.Is(err, ErrNodeOffline) {
		t.Fatalf("expected offline node error, got %v", err)
	}
	if _, err := scheduler.ScheduleContainer(context.Background(), &model.ScheduleRequest{Image: "alpine", NodeID: "unknown"}); !errors.Is(err, ErrNodeNotFound) {
		t.Fatalf("expected missing node error, got %v", err)
	}
}

func TestSelectBestNodeWithConstraintsAndFullLoad(t *testing.T) {
	docker := &schedulerDocker{}
	service := New(docker, cacherepo.New(), model.ModeWorker, "secret", "worker", "127.0.0.1", "3958")
	service.RegisterNode(&model.NodeInfo{ID: "full", Status: model.NodeStatusOnline, Labels: map[string]string{"gpu": "yes"}, CPU: 100, Memory: 100})
	best, err := service.SelectBestNodeWithConstraints(map[string]string{"gpu": "yes"})
	if err != nil || best.ID != "full" {
		t.Fatalf("100%% node should be selected: %#v, %v", best, err)
	}
	if _, err := service.SelectBestNodeWithConstraints(map[string]string{"gpu": "no"}); !errors.Is(err, ErrNoAvailableNodes) {
		t.Fatalf("expected unmet constraint error, got %v", err)
	}
}

func TestForwardToWorkerUsesRunSchemaAndNodeIdentity(t *testing.T) {
	t.Setenv("NODE_ALLOW_LOOPBACK", "true")
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/containers/run" || r.Method != http.MethodPost {
			t.Errorf("unexpected endpoint: %s %s", r.Method, r.URL.Path)
		}
		if !middleware.ValidateNodeRequestToken("master", r.Header.Get("X-Node-Token"), "secret", http.MethodPost, "/api/containers/run", "") {
			t.Error("invalid worker request token")
		}
		var body struct {
			Image, Name string
			Ports       []struct{ Host, Container string } `json:"ports"`
			Env         []struct{ Key, Value string }      `json:"env"`
			Labels      map[string]string                  `json:"labels"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Error(err)
			return
		}
		if len(body.Ports) != 2 || body.Ports[0].Host != "8080" || body.Ports[0].Container != "80/udp" || body.Ports[1].Host != "8081" || body.Ports[1].Container != "80" || body.Labels["x"] != "y" {
			t.Errorf("bad run schema: %#v", body)
		}
		if body.Image != "alpine" || body.Name != "demo" {
			t.Errorf("not normalized: %#v", body)
		}
		if len(body.Env) != 2 || body.Env[0].Key != "A" || body.Env[0].Value != "B" || body.Env[1].Key != "Z" || body.Env[1].Value != "last" {
			t.Errorf("bad env: %#v", body.Env)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"status":"success","container_id":"123456789012345"}`))
	}))
	defer server.Close()
	docker := &schedulerDocker{}
	service := New(docker, cacherepo.New(), model.ModeMaster, "secret", "master", "127.0.0.1", "3958")
	service.RegisterNode(&model.NodeInfo{ID: "worker-1", Name: "Worker One", Mode: model.ModeWorker, Status: model.NodeStatusOnline, Address: server.URL})
	response, err := NewScheduler(service, docker, "secret", nil).ScheduleContainer(context.Background(), &model.ScheduleRequest{Image: "  alpine  ", NodeID: "worker-1", Name: " demo ", Ports: map[string]string{"8080:80/udp": "", "8081": "80"}, Env: map[string]string{" Z ": "last", "A": "B", "": "drop", "  ": "drop"}, Labels: map[string]string{"x": "y"}})
	if err != nil {
		t.Fatal(err)
	}
	if response.NodeID != "worker-1" || response.NodeName != "Worker One" || response.Container["id"] != "123456789012" {
		t.Fatalf("unexpected worker response: %#v", response)
	}
}

func TestScheduleContainerAcceptsAllPortFormats(t *testing.T) {
	for _, tt := range []struct {
		key, value, target string
	}{
		{"8080", "80", "80/tcp"},
		{"8080", "80/udp", "80/udp"},
		{"8080:80", "", "80/tcp"},
		{"8080:80/udp", "", "80/udp"},
		{"web", "8080:80", "80/tcp"},
		{"web", "8080:80/udp", "80/udp"},
		{"8080", "80/sctp", "80/sctp"},
		{"8080", "80/tcp", "80/tcp"},
	} {
		t.Run(tt.key+"="+tt.value, func(t *testing.T) {
			docker := &schedulerDocker{}
			service := New(docker, cacherepo.New(), model.ModeWorker, "secret", "master", "", "")
			service.RegisterNode(&model.NodeInfo{ID: "master", Mode: model.ModeMaster})
			_, err := NewScheduler(service, docker, "secret", nil).ScheduleContainer(context.Background(), &model.ScheduleRequest{
				Image: "alpine", NodeID: "master", Ports: map[string]string{tt.key: tt.value},
			})
			if err != nil {
				t.Fatal(err)
			}
			port := nat.Port(tt.target)
			bindings := docker.host.PortBindings[port]
			if len(docker.host.PortBindings) != 1 || len(bindings) != 1 || bindings[0].HostPort != "8080" {
				t.Fatalf("port bindings: %#v", docker.host.PortBindings)
			}
			if _, ok := docker.config.ExposedPorts[port]; !ok {
				t.Fatalf("missing exposed port %q: %#v", port, docker.config.ExposedPorts)
			}
		})
	}
}

func TestScheduleContainerRejectsMalformedPortsBeforeDockerOrNodeSelection(t *testing.T) {
	for _, tt := range []struct{ key, value string }{
		{"web", "80:90:bad"}, {"80:90:bad", ""}, {"80:90", "8080:80"}, {"8080", "80/udp/tcp"},
		{"8080", "80/"}, {"8080", "80/http"}, {"8080", "65536"},
		{"0", "80"}, {"8080", "0"}, {"web", "80"}, {"8080", ""},
		{"1-2", "80"}, {"8080", "80-81"},
	} {
		t.Run(tt.key+"="+tt.value, func(t *testing.T) {
			scheduler := NewScheduler(nil, nil, "", nil)
			_, err := scheduler.ScheduleContainer(context.Background(), &model.ScheduleRequest{
				Image: "alpine", Ports: map[string]string{tt.key: tt.value},
			})
			var validation *ScheduleValidationError
			if !errors.As(err, &validation) {
				t.Fatalf("expected validation error, got %v", err)
			}
		})
	}
}

func TestSelectBestNodeWithEqualLoadPrefersLowestID(t *testing.T) {
	service := New(nil, nil, model.ModeWorker, "", "local", "", "")
	service.RegisterNode(&model.NodeInfo{ID: "z", Name: "A", CPU: 10, Memory: 30})
	service.RegisterNode(&model.NodeInfo{ID: "a", Name: "Z", CPU: 30, Memory: 10})
	for range 100 {
		best, err := service.SelectBestNodeWithConstraints(nil)
		if err != nil || best.ID != "a" {
			t.Fatalf("expected lowest ID, got %#v, %v", best, err)
		}
	}
}

func TestScheduleContainerRejectsInvalidWorkerResponses(t *testing.T) {
	t.Setenv("NODE_ALLOW_LOOPBACK", "true")
	for _, tt := range []struct {
		name, body, wantError string
		status                int
	}{
		{"error status", `{"status":"error","id":"abc","error":"creation failed"}`, "creation failed", 200},
		{"missing ID", `{"status":"success"}`, "container_id", 200},
		{"empty ID", `{"status":"success","id":"  ","container_id":""}`, "container_id", 200},
		{"missing status", `{"id":"abc"}`, "status", 200},
		{"invalid JSON", `{"status":"success","id":"abc"}{}`, "decode worker response", 200},
		{"oversize success", `{"status":"success","id":"abc"}` + strings.Repeat(" ", 1<<20), "exceeds", 200},
		{"oversize error", strings.Repeat(" ", (1<<20)+1), "exceeds", 500},
		{"HTTP error", `{"status":"error","error":"worker failure"}`, "worker failure", 500},
	} {
		t.Run(tt.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(tt.status)
				_, _ = w.Write([]byte(tt.body))
			}))
			defer server.Close()
			service := New(nil, nil, model.ModeWorker, "", "local", "", "")
			service.RegisterNode(&model.NodeInfo{ID: "worker", Mode: model.ModeWorker, Address: server.URL})
			result, err := NewScheduler(service, nil, "", nil).ScheduleContainer(context.Background(), &model.ScheduleRequest{Image: "alpine", NodeID: "worker"})
			if result != nil || err == nil || !strings.Contains(err.Error(), tt.wantError) {
				t.Fatalf("expected error containing %q, got result=%#v error=%v", tt.wantError, result, err)
			}
		})
	}
}
