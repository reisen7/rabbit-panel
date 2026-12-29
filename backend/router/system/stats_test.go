package system_test

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"

	"rabbit-panel/config"
	"rabbit-panel/repository/sqlite"
	"rabbit-panel/router/system"
	systemsvc "rabbit-panel/service/system"
)

type statsHistoryRepo struct {
	records []sqlite.SystemMetricRecord
	listErr error
}

func (r *statsHistoryRepo) InsertSystemMetric(sqlite.SystemMetricRecord) error {
	return nil
}

func (r *statsHistoryRepo) ListSystemMetrics(sinceUnix int64, limit int) ([]sqlite.SystemMetricRecord, error) {
	if r.listErr != nil {
		return nil, r.listErr
	}
	result := make([]sqlite.SystemMetricRecord, 0)
	for _, record := range r.records {
		if record.SampledAt < sinceUnix {
			continue
		}
		result = append(result, record)
		if limit > 0 && len(result) >= limit {
			break
		}
	}
	return result, nil
}

func (r *statsHistoryRepo) PruneSystemMetricsBefore(int64) (int64, error) {
	return 0, nil
}

func newStatsHistoryEngine(app *config.App) *gin.Engine {
	gin.SetMode(gin.TestMode)
	engine := gin.New()
	system.RegisterRead(engine.Group("/api"), app)
	return engine
}

func TestSystemStatsHistoryReturnsPointsAndNoStore(t *testing.T) {
	now := time.Unix(1_700_000_000, 0)
	repo := &statsHistoryRepo{records: []sqlite.SystemMetricRecord{{
		SampledAt:   now.Add(-time.Minute).Unix(),
		CPU:         12.346,
		Memory:      45.678,
		MemoryUsed:  1024,
		MemoryTotal: 4096,
		Disk:        99.994,
		DiskUsed:    2048,
		DiskTotal:   8192,
	}}}
	svc := systemsvc.NewMetricsService(repo, systemsvc.WithMetricsNow(func() time.Time { return now }))
	engine := newStatsHistoryEngine(&config.App{MetricsService: svc})

	req := httptest.NewRequest(http.MethodGet, "/api/system/stats/history?range=24h", nil)
	rec := httptest.NewRecorder()
	engine.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Header().Get("Cache-Control"), "no-store") {
		t.Fatalf("Cache-Control = %q, want no-store", rec.Header().Get("Cache-Control"))
	}
	var resp systemsvc.MetricsHistoryResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if resp.Range != "24h" || resp.IntervalSeconds != 30 || len(resp.Points) != 1 {
		t.Fatalf("unexpected response: %+v", resp)
	}
	point := resp.Points[0]
	if point.CPU != 12.35 || point.Memory != 45.68 || point.Disk != 99.99 ||
		point.MemoryUsed != 1024 || point.MemoryTotal != 4096 ||
		point.DiskUsed != 2048 || point.DiskTotal != 8192 {
		t.Fatalf("unexpected point: %+v", point)
	}
	body := rec.Body.String()
	for _, key := range []string{"timestamp", "time", "cpu", "memory", "disk", "memoryUsed", "memoryTotal", "diskUsed", "diskTotal", "intervalSeconds"} {
		if !strings.Contains(body, `"`+key+`"`) {
			t.Fatalf("response missing camelCase field %q: %s", key, body)
		}
	}
}

func TestSystemStatsHistoryDefaultsToOneHour(t *testing.T) {
	engine := newStatsHistoryEngine(&config.App{})
	req := httptest.NewRequest(http.MethodGet, "/api/system/stats/history", nil)
	rec := httptest.NewRecorder()
	engine.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Header().Get("Cache-Control"), "no-store") {
		t.Fatalf("Cache-Control = %q, want no-store", rec.Header().Get("Cache-Control"))
	}
	body := rec.Body.String()
	if !strings.Contains(body, `"range":"1h"`) || !strings.Contains(body, `"points":[]`) {
		t.Fatalf("unexpected empty response: %s", body)
	}
}

func TestSystemStatsHistoryRejectsInvalidRange(t *testing.T) {
	for _, tc := range []struct {
		name string
		app  *config.App
	}{
		{name: "without service", app: &config.App{}},
		{name: "with service", app: &config.App{MetricsService: systemsvc.NewMetricsService(&statsHistoryRepo{})}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			engine := newStatsHistoryEngine(tc.app)
			req := httptest.NewRequest(http.MethodGet, "/api/system/stats/history?range=2h", nil)
			rec := httptest.NewRecorder()
			engine.ServeHTTP(rec, req)
			if rec.Code != http.StatusBadRequest {
				t.Fatalf("status = %d, want 400, body = %s", rec.Code, rec.Body.String())
			}
			if !strings.Contains(rec.Header().Get("Cache-Control"), "no-store") {
				t.Fatalf("Cache-Control = %q, want no-store", rec.Header().Get("Cache-Control"))
			}
		})
	}
}

func TestSystemStatsHistoryReturnsServerErrorOnRepositoryFailure(t *testing.T) {
	svc := systemsvc.NewMetricsService(&statsHistoryRepo{listErr: errors.New("db down")})
	engine := newStatsHistoryEngine(&config.App{MetricsService: svc})

	req := httptest.NewRequest(http.MethodGet, "/api/system/stats/history?range=1h", nil)
	rec := httptest.NewRecorder()
	engine.ServeHTTP(rec, req)

	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("status = %d, want 500, body = %s", rec.Code, rec.Body.String())
	}
}
