package container

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/docker/docker/api/types"
	"github.com/docker/docker/api/types/container"
	"github.com/gin-gonic/gin"

	"rabbit-panel/config"
	model "rabbit-panel/model/container"
	dockerrepo "rabbit-panel/repository/docker"
)

type statsDocker struct {
	dockerrepo.Repository
	inspect types.ContainerJSON
	stats   types.StatsJSON
}

func (d *statsDocker) ContainerInspect(context.Context, string) (types.ContainerJSON, error) {
	return d.inspect, nil
}

func (d *statsDocker) ContainerStats(context.Context, string, bool) (types.ContainerStats, error) {
	payload, err := json.Marshal(d.stats)
	if err != nil {
		return types.ContainerStats{}, err
	}
	return types.ContainerStats{Body: io.NopCloser(bytes.NewReader(payload))}, nil
}

func TestHandleContainerStats(t *testing.T) {
	gin.SetMode(gin.TestMode)

	for _, tc := range []struct {
		name            string
		inspect         types.ContainerJSON
		stats           types.StatsJSON
		wantCPUPercent  float64
		wantMemoryLimit int64
		wantHasLimit    bool
	}{
		{
			name:    "nil HostConfig returns 200 without panic",
			inspect: types.ContainerJSON{ContainerJSONBase: &types.ContainerJSONBase{ID: "c1"}},
			stats: types.StatsJSON{Stats: types.Stats{
				MemoryStats: types.MemoryStats{Usage: 64 << 20, Limit: 128 << 20},
			}},
			wantMemoryLimit: 128 << 20,
			wantHasLimit:    false,
		},
		{
			name: "CPU total usage regression is clamped to zero",
			inspect: types.ContainerJSON{ContainerJSONBase: &types.ContainerJSONBase{
				ID:         "c1",
				HostConfig: &container.HostConfig{Resources: container.Resources{Memory: 512 << 20}},
			}},
			stats: types.StatsJSON{Stats: types.Stats{
				CPUStats: types.CPUStats{
					CPUUsage:    types.CPUUsage{TotalUsage: 100},
					SystemUsage: 2000,
					OnlineCPUs:  2,
				},
				PreCPUStats: types.CPUStats{
					CPUUsage:    types.CPUUsage{TotalUsage: 500},
					SystemUsage: 1000,
					OnlineCPUs:  2,
				},
				MemoryStats: types.MemoryStats{Usage: 64 << 20, Limit: 128 << 20},
			}},
			wantCPUPercent:  0,
			wantMemoryLimit: 512 << 20,
			wantHasLimit:    true,
		},
		{
			name: "CPU system usage regression is clamped to zero",
			inspect: types.ContainerJSON{ContainerJSONBase: &types.ContainerJSONBase{
				ID:         "c1",
				HostConfig: &container.HostConfig{Resources: container.Resources{Memory: 512 << 20}},
			}},
			stats: types.StatsJSON{Stats: types.Stats{
				CPUStats: types.CPUStats{
					CPUUsage:    types.CPUUsage{TotalUsage: 500},
					SystemUsage: 2000,
					OnlineCPUs:  2,
				},
				PreCPUStats: types.CPUStats{
					CPUUsage:    types.CPUUsage{TotalUsage: 100},
					SystemUsage: 4000,
					OnlineCPUs:  2,
				},
				MemoryStats: types.MemoryStats{Usage: 64 << 20, Limit: 128 << 20},
			}},
			wantCPUPercent:  0,
			wantMemoryLimit: 512 << 20,
			wantHasLimit:    true,
		},
		{
			name: "normal CPU counters compute percentage",
			inspect: types.ContainerJSON{ContainerJSONBase: &types.ContainerJSONBase{
				ID:         "c1",
				HostConfig: &container.HostConfig{Resources: container.Resources{Memory: 512 << 20}},
			}},
			stats: types.StatsJSON{Stats: types.Stats{
				CPUStats: types.CPUStats{
					CPUUsage:    types.CPUUsage{TotalUsage: 200},
					SystemUsage: 1500,
					OnlineCPUs:  2,
				},
				PreCPUStats: types.CPUStats{
					CPUUsage:    types.CPUUsage{TotalUsage: 100},
					SystemUsage: 1000,
					OnlineCPUs:  2,
				},
				MemoryStats: types.MemoryStats{Usage: 64 << 20, Limit: 128 << 20},
			}},
			wantCPUPercent:  40,
			wantMemoryLimit: 512 << 20,
			wantHasLimit:    true,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			docker := &statsDocker{inspect: tc.inspect, stats: tc.stats}
			r := &handlers{app: &config.App{DockerRepo: docker}}
			router := gin.New()
			router.GET("/stats", r.handleContainerStats)

			rec := httptest.NewRecorder()
			router.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/stats?id=c1", nil))
			if rec.Code != http.StatusOK {
				t.Fatalf("status = %d, want 200: %s", rec.Code, rec.Body.String())
			}
			var got model.ContainerStats
			if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
				t.Fatal(err)
			}
			if got.CPUPercent != tc.wantCPUPercent {
				t.Fatalf("cpu_percent = %v, want %v", got.CPUPercent, tc.wantCPUPercent)
			}
			if got.MemoryLimit != tc.wantMemoryLimit || got.HasMemoryLimit != tc.wantHasLimit {
				t.Fatalf("memory limit = %d (has=%v), want %d (has=%v)", got.MemoryLimit, got.HasMemoryLimit, tc.wantMemoryLimit, tc.wantHasLimit)
			}
		})
	}
}
