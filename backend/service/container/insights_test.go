package container

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"sync/atomic"
	"testing"

	"github.com/docker/docker/api/types"
	"github.com/docker/docker/api/types/container"
	"github.com/docker/docker/api/types/image"
	"github.com/docker/docker/api/types/volume"
	"github.com/docker/go-connections/nat"

	cacherepo "rabbit-panel/repository/cache"
	dockerrepo "rabbit-panel/repository/docker"
)

type insightsDockerMock struct {
	dockerrepo.Repository
	containers []types.Container
	inspects   map[string]types.ContainerJSON
	stats      map[string]types.StatsJSON
	images     []image.Summary
	volumes    []*volume.Volume
	statsCalls atomic.Int64
}

func (m *insightsDockerMock) ContainerList(_ context.Context, opts types.ContainerListOptions) ([]types.Container, error) {
	if opts.Filters.Len() > 0 && opts.Filters.ExactMatch("status", "running") {
		out := make([]types.Container, 0)
		for _, c := range m.containers {
			if c.State == "running" {
				out = append(out, c)
			}
		}
		return out, nil
	}
	return m.containers, nil
}

func (m *insightsDockerMock) ContainerInspect(_ context.Context, id string) (types.ContainerJSON, error) {
	return m.inspects[id], nil
}

func (m *insightsDockerMock) ContainerStats(_ context.Context, id string, _ bool) (types.ContainerStats, error) {
	m.statsCalls.Add(1)
	payload, _ := json.Marshal(m.stats[id])
	return types.ContainerStats{Body: io.NopCloser(bytes.NewReader(payload))}, nil
}

func (m *insightsDockerMock) ImageList(_ context.Context, _ types.ImageListOptions) ([]image.Summary, error) {
	return m.images, nil
}

func (m *insightsDockerMock) VolumeList(_ context.Context, _ volume.ListOptions) (volume.ListResponse, error) {
	return volume.ListResponse{Volumes: m.volumes}, nil
}

func TestGetTopContainersSortsAndCaches(t *testing.T) {
	mock := &insightsDockerMock{
		containers: []types.Container{
			{ID: "aaaa111122223333", Names: []string{"/low"}, Image: "nginx", State: "running"},
			{ID: "bbbb111122223333", Names: []string{"/high"}, Image: "postgres", State: "running"},
		},
		inspects: map[string]types.ContainerJSON{
			"aaaa111122223333": {ContainerJSONBase: &types.ContainerJSONBase{ID: "aaaa111122223333", HostConfig: &container.HostConfig{Resources: container.Resources{Memory: 512 << 20}}}},
			"bbbb111122223333": {ContainerJSONBase: &types.ContainerJSONBase{ID: "bbbb111122223333", HostConfig: &container.HostConfig{Resources: container.Resources{Memory: 0}}}},
		},
		stats: map[string]types.StatsJSON{
			"aaaa111122223333": {
				Stats: types.Stats{
					CPUStats:    types.CPUStats{CPUUsage: types.CPUUsage{TotalUsage: 200}, SystemUsage: 1000, OnlineCPUs: 1},
					PreCPUStats: types.CPUStats{CPUUsage: types.CPUUsage{TotalUsage: 100}, SystemUsage: 500},
					MemoryStats: types.MemoryStats{Usage: 100 << 20, Limit: 1024 << 20},
				},
			},
			"bbbb111122223333": {
				Stats: types.Stats{
					CPUStats:    types.CPUStats{CPUUsage: types.CPUUsage{TotalUsage: 400}, SystemUsage: 1000, OnlineCPUs: 1},
					PreCPUStats: types.CPUStats{CPUUsage: types.CPUUsage{TotalUsage: 100}, SystemUsage: 500},
					MemoryStats: types.MemoryStats{Usage: 300 << 20, Limit: 1024 << 20},
				},
			},
		},
	}

	svc := New(mock, cacherepo.New())
	resp, err := svc.GetTopContainers(context.Background(), false)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if resp.TotalRunning != 2 || len(resp.Items) != 2 {
		t.Fatalf("unexpected counts: %+v", resp)
	}
	if resp.Items[0].Name != "high" || resp.Items[1].Name != "low" {
		t.Fatalf("expected high first, got %+v", resp.Items)
	}
	if resp.Items[0].HasMemoryLimit || !resp.Items[1].HasMemoryLimit {
		t.Fatalf("unexpected memory limit flags: %+v", resp.Items)
	}

	firstCalls := mock.statsCalls.Load()
	// Second call within TTL uses cache.
	if _, err := svc.GetTopContainers(context.Background(), false); err != nil {
		t.Fatalf("cached call failed: %v", err)
	}
	if mock.statsCalls.Load() != firstCalls {
		t.Fatalf("expected cached response without extra stats calls, got %d vs %d", mock.statsCalls.Load(), firstCalls)
	}
	// Explicit refresh bypasses cache.
	if _, err := svc.GetTopContainers(context.Background(), true); err != nil {
		t.Fatalf("refresh call failed: %v", err)
	}
	if mock.statsCalls.Load() <= firstCalls {
		t.Fatalf("expected refresh to query Docker stats again")
	}
}

func TestRunHealthAuditDetectsRulesAndComputesScore(t *testing.T) {
	port3306, _ := nat.NewPort("tcp", "3306")
	port6379, _ := nat.NewPort("tcp", "6379")

	mock := &insightsDockerMock{
		containers: []types.Container{
			{ID: "db00112233445566", Names: []string{"/mysql"}, Image: "mysql:8", State: "running"},
			{ID: "safe112233445566", Names: []string{"/redis-local"}, Image: "redis:7", State: "running"},
			{ID: "crash12233445566", Names: []string{"/worker"}, Image: "app:1", State: "exited"},
		},
		inspects: map[string]types.ContainerJSON{
			"db00112233445566": {
				ContainerJSONBase: &types.ContainerJSONBase{
					ID:    "db00112233445566",
					Name:  "/mysql",
					State: &types.ContainerState{Running: true},
					HostConfig: &container.HostConfig{
						Privileged: true,
						PortBindings: nat.PortMap{
							port3306: {{HostIP: "0.0.0.0", HostPort: "3306"}},
						},
					},
				},
			},
			"safe112233445566": {
				ContainerJSONBase: &types.ContainerJSONBase{
					ID:    "safe112233445566",
					Name:  "/redis-local",
					State: &types.ContainerState{Running: true},
					HostConfig: &container.HostConfig{
						Resources: container.Resources{Memory: 256 << 20},
						PortBindings: nat.PortMap{
							port6379: {{HostIP: "127.0.0.1", HostPort: "6379"}},
						},
					},
				},
			},
			"crash12233445566": {
				ContainerJSONBase: &types.ContainerJSONBase{
					ID:           "crash12233445566",
					Name:         "/worker",
					RestartCount: 6,
					State:        &types.ContainerState{Running: false, ExitCode: 137, OOMKilled: true},
					HostConfig:   &container.HostConfig{},
				},
			},
		},
		images:  []image.Summary{{ID: "sha256:dangling", Size: 50 << 20}},
		volumes: []*volume.Volume{{Name: "orphan-vol"}},
	}

	svc := New(mock, cacherepo.New())
	audit, err := svc.RunHealthAudit(context.Background())
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if audit.ScannedContainers != 3 {
		t.Fatalf("scanned = %d, want 3", audit.ScannedContainers)
	}
	rules := make(map[string]bool)
	for _, f := range audit.Findings {
		rules[f.Rule+":"+f.TargetName] = true
	}
	for _, expected := range []string{
		"public_db_port:mysql",
		"privileged_container:mysql",
		"no_memory_limit:mysql",
		"abnormal_container:worker",
		"unused_images:images",
		"unused_volumes:volumes",
		"stopped_containers:containers",
	} {
		if !rules[expected] {
			t.Fatalf("missing expected finding %q in %+v", expected, audit.Findings)
		}
	}
	if rules["public_db_port:redis-local"] {
		t.Fatalf("localhost-bound redis must NOT be flagged as public_db_port")
	}
	if audit.Summary.High != 3 || audit.Summary.Medium != 1 || audit.Summary.Low != 3 {
		t.Fatalf("unexpected summary: %+v", audit.Summary)
	}
	if audit.Score >= 100 || audit.Score < 0 {
		t.Fatalf("unexpected score: %d", audit.Score)
	}
}

func TestGetTopContainersCapsScanAtMaxLimit(t *testing.T) {
	total := maxInsightsScanContainers + 25
	containers := make([]types.Container, 0, total)
	inspects := make(map[string]types.ContainerJSON, total)
	stats := make(map[string]types.StatsJSON, total)
	for i := 0; i < total; i++ {
		id := "cap000000000" + string(rune('a'+(i%26))) + string(rune('0'+(i/26)%10)) + string(rune('0'+i%10))
		containers = append(containers, types.Container{ID: id, Names: []string{"/" + id}, Image: "nginx", State: "running"})
		inspects[id] = types.ContainerJSON{ContainerJSONBase: &types.ContainerJSONBase{ID: id, HostConfig: &container.HostConfig{}}}
		stats[id] = types.StatsJSON{}
	}
	mock := &insightsDockerMock{containers: containers, inspects: inspects, stats: stats}
	svc := New(mock, cacherepo.New())
	resp, err := svc.GetTopContainers(context.Background(), true)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if resp.TotalRunning != total {
		t.Fatalf("total_running = %d, want %d", resp.TotalRunning, total)
	}
	if got := mock.statsCalls.Load(); got != int64(maxInsightsScanContainers) {
		t.Fatalf("stats calls = %d, want capped %d", got, maxInsightsScanContainers)
	}
}

func TestGetTopContainersHandlesMissingInspectBaseWithoutPanic(t *testing.T) {
	mock := &insightsDockerMock{
		containers: []types.Container{
			{ID: "empty11223344", Names: []string{"/incomplete"}, Image: "nginx", State: "running"},
		},
		inspects: map[string]types.ContainerJSON{
			"empty11223344": {},
		},
		stats: map[string]types.StatsJSON{
			"empty11223344": {
				Stats: types.Stats{
					MemoryStats: types.MemoryStats{Usage: 50 << 20, Limit: 1024 << 20},
				},
			},
		},
	}
	svc := New(mock, cacherepo.New())
	resp, err := svc.GetTopContainers(context.Background(), true)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(resp.Items) != 1 || resp.Items[0].Name != "incomplete" {
		t.Fatalf("unexpected items: %+v", resp.Items)
	}
}

func TestRunHealthAuditHandlesMissingInspectBaseWithoutPanic(t *testing.T) {
	mock := &insightsDockerMock{
		containers: []types.Container{
			{ID: "empty11223344", Names: []string{"/incomplete"}, Image: "nginx", State: "running"},
		},
		inspects: map[string]types.ContainerJSON{
			"empty11223344": {},
		},
	}
	svc := New(mock, cacherepo.New())
	audit, err := svc.RunHealthAudit(context.Background())
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if audit.ScannedContainers != 1 {
		t.Fatalf("scanned = %d, want 1", audit.ScannedContainers)
	}
}

func TestCalcCPUPercentHandlesCounterRegression(t *testing.T) {
	for _, tc := range []struct {
		name string
		cpu  types.CPUStats
		pre  types.CPUStats
		want float64
	}{
		{
			name: "total usage regression returns zero",
			cpu:  types.CPUStats{CPUUsage: types.CPUUsage{TotalUsage: 100}, SystemUsage: 2000, OnlineCPUs: 2},
			pre:  types.CPUStats{CPUUsage: types.CPUUsage{TotalUsage: 500}, SystemUsage: 1000},
			want: 0,
		},
		{
			name: "system usage regression returns zero",
			cpu:  types.CPUStats{CPUUsage: types.CPUUsage{TotalUsage: 500}, SystemUsage: 2000, OnlineCPUs: 2},
			pre:  types.CPUStats{CPUUsage: types.CPUUsage{TotalUsage: 100}, SystemUsage: 4000},
			want: 0,
		},
		{
			name: "equal counters return zero",
			cpu:  types.CPUStats{CPUUsage: types.CPUUsage{TotalUsage: 100}, SystemUsage: 1000, OnlineCPUs: 1},
			pre:  types.CPUStats{CPUUsage: types.CPUUsage{TotalUsage: 100}, SystemUsage: 1000},
			want: 0,
		},
		{
			name: "normal counters compute percentage",
			cpu:  types.CPUStats{CPUUsage: types.CPUUsage{TotalUsage: 200}, SystemUsage: 1500, OnlineCPUs: 2},
			pre:  types.CPUStats{CPUUsage: types.CPUUsage{TotalUsage: 100}, SystemUsage: 1000},
			want: 40,
		},
		{
			name: "per-cpu usage fallback computes percentage",
			cpu:  types.CPUStats{CPUUsage: types.CPUUsage{TotalUsage: 200, PercpuUsage: make([]uint64, 4)}, SystemUsage: 1500},
			pre:  types.CPUStats{CPUUsage: types.CPUUsage{TotalUsage: 100}, SystemUsage: 1000},
			want: 80,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := calcCPUPercent(tc.cpu, tc.pre); got != tc.want {
				t.Fatalf("calcCPUPercent = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestGetTopContainersReturnsZeroCPUOnCounterRegression(t *testing.T) {
	mock := &insightsDockerMock{
		containers: []types.Container{
			{ID: "regress11223344", Names: []string{"/restarted"}, Image: "nginx", State: "running"},
		},
		inspects: map[string]types.ContainerJSON{
			"regress11223344": {ContainerJSONBase: &types.ContainerJSONBase{ID: "regress11223344", HostConfig: &container.HostConfig{}}},
		},
		stats: map[string]types.StatsJSON{
			"regress11223344": {
				Stats: types.Stats{
					CPUStats:    types.CPUStats{CPUUsage: types.CPUUsage{TotalUsage: 100}, SystemUsage: 1000, OnlineCPUs: 1},
					PreCPUStats: types.CPUStats{CPUUsage: types.CPUUsage{TotalUsage: 500}, SystemUsage: 2000},
				},
			},
		},
	}
	svc := New(mock, cacherepo.New())
	resp, err := svc.GetTopContainers(context.Background(), true)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(resp.Items) != 1 || resp.Items[0].CPUPercent != 0 {
		t.Fatalf("expected zero CPU percent on counter regression, got %+v", resp.Items)
	}
}
