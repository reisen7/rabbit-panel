package container

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/docker/docker/api/types"
	"github.com/docker/docker/api/types/container"
	"github.com/docker/docker/api/types/mount"
	"github.com/docker/docker/api/types/network"
	"github.com/docker/go-connections/nat"
	"github.com/gin-gonic/gin"

	"rabbit-panel/config"
	"rabbit-panel/exec"
	model "rabbit-panel/model/container"
	dockerrepo "rabbit-panel/repository/docker"
)

type inspectExportDocker struct {
	dockerrepo.Repository
	inspect types.ContainerJSON
}

func (d *inspectExportDocker) ContainerInspect(context.Context, string) (types.ContainerJSON, error) {
	return d.inspect, nil
}

func exportInspectFixture() types.ContainerJSON {
	const fullID = "abcdef1234567890abcdef1234567890abcdef1234567890abcdef1234567890"
	pidsLimit := int64(256)
	oomKillDisable := false
	host := &container.HostConfig{
		AutoRemove:     false,
		NetworkMode:    "bridge",
		PortBindings:   nat.PortMap{"80/tcp": {{HostIP: "0.0.0.0", HostPort: "8080"}}},
		DNS:            []string{"8.8.8.8"},
		DNSSearch:      []string{"local"},
		ExtraHosts:     []string{"host:1.2.3.4"},
		ReadonlyRootfs: false,
		RestartPolicy:  container.RestartPolicy{Name: "always", MaximumRetryCount: 2},
		Resources: container.Resources{
			Memory:            512 << 20,
			MemorySwap:        -1,
			MemoryReservation: 128 << 20,
			CPUPeriod:         100000,
			CPUQuota:          50000,
			CPUShares:         512,
			CpusetCpus:        "0",
			CpusetMems:        "0",
			PidsLimit:         &pidsLimit,
			OomKillDisable:    &oomKillDisable,
			Devices: []container.DeviceMapping{
				{PathOnHost: "/dev/kvm", PathInContainer: "/dev/kvm", CgroupPermissions: "rwm"},
			},
		},
		Privileged:      false,
		CapAdd:          []string{"NET_ADMIN"},
		CapDrop:         []string{"MKNOD"},
		SecurityOpt:     []string{"no-new-privileges"},
		LogConfig:       container.LogConfig{Type: "json-file", Config: map[string]string{"max-size": "10m"}},
		Binds:           []string{"/srv:/data:ro,z"},
		PublishAllPorts: true,
		VolumesFrom:     []string{"other:ro"},
		Tmpfs:           map[string]string{"/tmp": "size=64m"},
		Mounts:          []mount.Mount{},
	}
	return types.ContainerJSON{
		ContainerJSONBase: &types.ContainerJSONBase{
			ID:      fullID,
			Name:    "/web",
			Image:   "sha256:imageid",
			Created: "2026-01-01T00:00:00Z",
			State: &types.ContainerState{
				Status:     "running",
				Running:    true,
				Paused:     false,
				Pid:        123,
				ExitCode:   0,
				OOMKilled:  false,
				StartedAt:  "2026-01-01T00:00:01Z",
				FinishedAt: "0001-01-01T00:00:00Z",
			},
			HostConfig: host,
		},
		Config: &container.Config{
			Hostname:     "web-host",
			Domainname:   "local",
			Image:        "nginx:latest",
			WorkingDir:   "/app",
			Env:          []string{"A=1", "B=2"},
			Cmd:          []string{"nginx", "-g", "daemon off;"},
			Entrypoint:   []string{"/docker-entrypoint.sh"},
			User:         "1000:1000",
			Tty:          true,
			OpenStdin:    true,
			ExposedPorts: nat.PortSet{"80/tcp": {}},
			Healthcheck: &container.HealthConfig{
				Test:     []string{"CMD-SHELL", "exit 0"},
				Interval: 30 * time.Second,
				Timeout:  5 * time.Second,
				Retries:  3,
			},
			Labels:  map[string]string{"app": "web"},
			Volumes: map[string]struct{}{"/data": {}},
		},
		Mounts: []types.MountPoint{
			{Type: mount.TypeBind, Source: "/srv", Destination: "/data", RW: false, Mode: "ro,z"},
		},
		NetworkSettings: &types.NetworkSettings{
			DefaultNetworkSettings: types.DefaultNetworkSettings{
				MacAddress: "02:42:ac:11:00:02",
				IPAddress:  "172.17.0.2",
				Gateway:    "172.17.0.1",
			},
			Networks: map[string]*network.EndpointSettings{
				"bridge": {
					Aliases:    []string{fullID, "abcdef123456", "web-alias"},
					IPAddress:  "172.17.0.2",
					IPAMConfig: &network.EndpointIPAMConfig{IPv4Address: "172.17.0.50"},
				},
			},
		},
	}
}

func TestInspectIncludesExportDetailsAndKeepsLegacyFields(t *testing.T) {
	gin.SetMode(gin.TestMode)
	engine := gin.New()
	r := handlers{app: &config.App{TerminalService: exec.NewTerminalService(&inspectExportDocker{inspect: exportInspectFixture()})}}
	engine.GET("/inspect", r.handleContainerInspect)

	rec := httptest.NewRecorder()
	engine.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/inspect?id=abcdef123456", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
	}
	if got := rec.Header().Get("Cache-Control"); got != "private, no-store" {
		t.Fatalf("Cache-Control = %q", got)
	}

	var raw map[string]json.RawMessage
	if err := json.Unmarshal(rec.Body.Bytes(), &raw); err != nil {
		t.Fatal(err)
	}
	legacyKeys := []string{
		"id", "revision", "isSelf", "autoRemove", "fullId", "name", "image", "imageId",
		"created", "started", "finished", "state", "running", "has_healthcheck", "paused",
		"pid", "exitCode", "oomKilled", "restartCount", "platform", "hostname", "domainname",
		"networkMode", "ports", "dns", "dnsSearch", "extraHosts", "macAddress", "ipAddress",
		"gateway", "volumes", "workingDir", "readOnly", "env", "cmd", "entrypoint", "user",
		"tty", "stdin", "restart", "restartMaxRetry", "memory", "memorySwap", "memoryRes",
		"cpus", "cpuShares", "cpusetCpus", "cpusetMems", "cpuPeriod", "cpuQuota", "pidsLimit",
		"oomKillDisable", "privileged", "capAdd", "capDrop", "securityOpt", "labels",
		"logDriver", "logOptions",
	}
	for _, key := range legacyKeys {
		if _, ok := raw[key]; !ok {
			t.Fatalf("inspect response missing legacy key %q", key)
		}
	}
	if _, ok := raw["exportDetails"]; !ok {
		t.Fatalf("inspect response missing exportDetails: %s", rec.Body.String())
	}

	var data struct {
		ID             string              `json:"id"`
		FullID         string              `json:"fullId"`
		Name           string              `json:"name"`
		Image          string              `json:"image"`
		ImageID        string              `json:"imageId"`
		HasHealthcheck bool                `json:"has_healthcheck"`
		IsSelf         bool                `json:"isSelf"`
		Memory         float64             `json:"memory"`
		MemorySwap     int64               `json:"memorySwap"`
		MemoryRes      int64               `json:"memoryRes"`
		CPUs           float64             `json:"cpus"`
		Ports          []map[string]string `json:"ports"`
		Env            []map[string]string `json:"env"`
		Volumes        []map[string]any    `json:"volumes"`
		ExportDetails  model.ExportDetails `json:"exportDetails"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &data); err != nil {
		t.Fatal(err)
	}
	if data.ID != "abcdef123456" || data.FullID != exportInspectFixture().ID || data.Name != "web" ||
		data.Image != "nginx:latest" || data.ImageID != "sha256:imageid" {
		t.Fatalf("legacy identity fields changed: %+v", data)
	}
	if !data.HasHealthcheck || data.IsSelf {
		t.Fatalf("has_healthcheck=%v isSelf=%v", data.HasHealthcheck, data.IsSelf)
	}
	// Legacy memorySwap divides MemorySwap bytes by 1024*1024 (-1 -> 0); exportDetails.MemorySwapBytes preserves "-1".
	if data.Memory != 512 || data.MemorySwap != 0 || data.MemoryRes != 128 || data.CPUs != 0.5 {
		t.Fatalf("legacy resource fields changed: memory=%v swap=%v res=%v cpus=%v", data.Memory, data.MemorySwap, data.MemoryRes, data.CPUs)
	}
	if len(data.Ports) != 1 || data.Ports[0]["container"] != "80/tcp" || data.Ports[0]["host"] != "8080" {
		t.Fatalf("ports = %+v", data.Ports)
	}
	if len(data.Env) != 2 || len(data.Volumes) != 1 {
		t.Fatalf("env=%+v volumes=%+v", data.Env, data.Volumes)
	}

	details := data.ExportDetails
	if details.MemoryBytes != "536870912" || details.MemorySwapBytes != "-1" || details.MemoryReservationBytes != "134217728" {
		t.Fatalf("export memory = %+v", details)
	}
	if !details.PublishAllPorts || len(details.ExposedPorts) != 1 || details.ExposedPorts[0] != "80/tcp" {
		t.Fatalf("export ports = %+v", details)
	}
	if len(details.Devices) != 1 || details.Devices[0].HostPath != "/dev/kvm" || details.Devices[0].Permissions != "rwm" {
		t.Fatalf("export devices = %+v", details.Devices)
	}
	if len(details.Networks) != 1 || details.Networks[0].Name != "bridge" ||
		details.Networks[0].IPv4Address != "172.17.0.50" ||
		len(details.Networks[0].Aliases) != 1 || details.Networks[0].Aliases[0] != "web-alias" {
		t.Fatalf("export networks = %+v", details.Networks)
	}
	if len(details.Mounts) != 1 || details.Mounts[0].Type != "bind" || details.Mounts[0].Source != "/srv" ||
		details.Mounts[0].Target != "/data" || !details.Mounts[0].ReadOnly || details.Mounts[0].SELinux != "z" {
		t.Fatalf("export mounts = %+v", details.Mounts)
	}
	if details.Healthcheck == nil || len(details.Healthcheck.Test) != 2 || details.Healthcheck.Test[0] != "CMD-SHELL" ||
		details.Healthcheck.Interval != "30s" || details.Healthcheck.Timeout != "5s" || details.Healthcheck.Retries != 3 {
		t.Fatalf("export healthcheck = %+v", details.Healthcheck)
	}
	if len(details.VolumesFrom) != 1 || details.VolumesFrom[0] != "other:ro" || details.Tmpfs["/tmp"] != "size=64m" {
		t.Fatalf("export volumesFrom=%v tmpfs=%v", details.VolumesFrom, details.Tmpfs)
	}
}
