package system

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"rabbit-panel/repository/sqlite"
)

type fakeMetricsRepo struct {
	mu           sync.Mutex
	records      []sqlite.SystemMetricRecord
	pruneCutoffs []int64
	insertErr    error
	listErr      error
}

func (f *fakeMetricsRepo) InsertSystemMetric(record sqlite.SystemMetricRecord) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.insertErr != nil {
		return f.insertErr
	}
	f.records = append(f.records, record)
	return nil
}

func (f *fakeMetricsRepo) ListSystemMetrics(sinceUnix int64, limit int) ([]sqlite.SystemMetricRecord, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.listErr != nil {
		return nil, f.listErr
	}
	result := make([]sqlite.SystemMetricRecord, 0)
	for _, record := range f.records {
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

func (f *fakeMetricsRepo) PruneSystemMetricsBefore(cutoffUnix int64) (int64, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.pruneCutoffs = append(f.pruneCutoffs, cutoffUnix)
	return 0, nil
}

func (f *fakeMetricsRepo) recordCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.records)
}

func (f *fakeMetricsRepo) snapshot() ([]sqlite.SystemMetricRecord, []int64) {
	f.mu.Lock()
	defer f.mu.Unlock()
	records := append([]sqlite.SystemMetricRecord(nil), f.records...)
	cutoffs := append([]int64(nil), f.pruneCutoffs...)
	return records, cutoffs
}

func TestMetricsHistoryRangeValidation(t *testing.T) {
	svc := NewMetricsService(&fakeMetricsRepo{})

	for _, tc := range []struct {
		input string
		want  string
	}{
		{"", "1h"},
		{"1h", "1h"},
		{"6h", "6h"},
		{"24h", "24h"},
	} {
		resp, err := svc.History(tc.input)
		if err != nil {
			t.Fatalf("range %q: unexpected error %v", tc.input, err)
		}
		if resp.Range != tc.want {
			t.Fatalf("range %q: Range = %q, want %q", tc.input, resp.Range, tc.want)
		}
		if resp.IntervalSeconds != 30 {
			t.Fatalf("range %q: IntervalSeconds = %d, want 30", tc.input, resp.IntervalSeconds)
		}
		if resp.Points == nil || len(resp.Points) != 0 {
			t.Fatalf("range %q: expected non-nil empty points, got %#v", tc.input, resp.Points)
		}
	}

	for _, invalid := range []string{"2h", "12h", "24H", "abc", "1h "} {
		if _, err := svc.History(invalid); !errors.Is(err, ErrInvalidMetricsRange) {
			t.Fatalf("range %q: err = %v, want ErrInvalidMetricsRange", invalid, err)
		}
	}
}

func TestMetricsHistoryEmptyIsNonNilJSONArray(t *testing.T) {
	svc := NewMetricsService(&fakeMetricsRepo{})
	resp, err := svc.History("1h")
	if err != nil {
		t.Fatalf("history: %v", err)
	}
	if resp.Points == nil {
		t.Fatal("points must be non-nil")
	}
	payload, err := json.Marshal(resp)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	if !strings.Contains(string(payload), `"points":[]`) {
		t.Fatalf("expected empty JSON array, got %s", payload)
	}
}

func TestMetricsServiceCollectsInitialAndPeriodicSamples(t *testing.T) {
	repo := &fakeMetricsRepo{}
	base := time.Unix(1_700_000_000, 0)
	var nowCalls atomic.Int64
	var sampleCalls atomic.Int64

	svc := NewMetricsService(repo,
		WithMetricsInterval(15*time.Millisecond),
		WithMetricsNow(func() time.Time {
			n := nowCalls.Add(1)
			return base.Add(time.Duration(n) * time.Second)
		}),
		WithMetricsSampler(func() MetricSample {
			n := sampleCalls.Add(1)
			return MetricSample{
				CPU:         float64(n),
				Memory:      50.5,
				MemoryUsed:  uint64(1000 + n),
				MemoryTotal: 8000,
				Disk:        60.5,
				DiskUsed:    2000,
				DiskTotal:   10000,
			}
		}),
	)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	svc.Start(ctx)
	svc.Start(ctx) // idempotent

	deadline := time.Now().Add(2 * time.Second)
	for repo.recordCount() < 3 && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	if repo.recordCount() < 3 {
		t.Fatalf("expected at least 3 samples (initial + periodic), got %d", repo.recordCount())
	}

	cancel()
	closeCtx, closeCancel := context.WithTimeout(context.Background(), time.Second)
	defer closeCancel()
	svc.Close(closeCtx)

	records, cutoffs := repo.snapshot()
	if records[0].SampledAt != base.Add(time.Second).Unix() {
		t.Fatalf("first sample timestamp = %d, want immediate initial sample at %d", records[0].SampledAt, base.Add(time.Second).Unix())
	}
	if records[0].CPU != 1 || records[0].MemoryUsed != 1001 || records[0].DiskTotal != 10000 {
		t.Fatalf("unexpected first sample: %+v", records[0])
	}
	for i := 1; i < len(records); i++ {
		if records[i].SampledAt <= records[i-1].SampledAt {
			t.Fatalf("samples not increasing: %+v", records)
		}
	}
	if len(cutoffs) == 0 {
		t.Fatal("expected prune cutoff to be invoked")
	}
	wantCutoff := records[0].SampledAt - int64(metricsPruneWindow/time.Second)
	if cutoffs[0] != wantCutoff {
		t.Fatalf("prune cutoff = %d, want %d", cutoffs[0], wantCutoff)
	}

	countAfterClose := repo.recordCount()
	time.Sleep(50 * time.Millisecond)
	if repo.recordCount() != countAfterClose {
		t.Fatalf("collector kept running after Close: %d -> %d", countAfterClose, repo.recordCount())
	}
}

func TestMetricsServiceCloseWaitsForCollector(t *testing.T) {
	repo := &fakeMetricsRepo{}
	started := make(chan struct{})
	release := make(chan struct{})

	svc := NewMetricsService(repo,
		WithMetricsInterval(time.Hour),
		WithMetricsSampler(func() MetricSample {
			select {
			case started <- struct{}{}:
			default:
			}
			<-release
			return MetricSample{}
		}),
	)

	ctx, cancel := context.WithCancel(context.Background())
	svc.Start(ctx)
	select {
	case <-started:
	case <-time.After(time.Second):
		t.Fatal("collector did not start")
	}
	cancel()

	// Close must respect ctx while the sampler is still in flight.
	shortCtx, shortCancel := context.WithTimeout(context.Background(), 30*time.Millisecond)
	defer shortCancel()
	start := time.Now()
	svc.Close(shortCtx)
	if elapsed := time.Since(start); elapsed < 20*time.Millisecond {
		t.Fatalf("Close returned before collector exited: %v", elapsed)
	}

	close(release)
	waitCtx, waitCancel := context.WithTimeout(context.Background(), time.Second)
	defer waitCancel()
	svc.Close(waitCtx)
	if repo.recordCount() != 1 {
		t.Fatalf("expected exactly one sample, got %d", repo.recordCount())
	}
}

func TestMetricsHistoryDownsamplesSixHourRange(t *testing.T) {
	if 1700000000%180 != 80 {
		t.Fatal("test assumption about timestamp alignment changed")
	}
	base := int64(1699999920) // aligned to 180s buckets
	now := time.Unix(base+600, 0)
	repo := &fakeMetricsRepo{}
	for i := 0; i < 100; i++ {
		repo.records = append(repo.records, sqlite.SystemMetricRecord{
			SampledAt:   base + int64(i),
			CPU:         10,
			Memory:      20,
			Disk:        30,
			MemoryUsed:  uint64(100 + i),
			MemoryTotal: 8000,
			DiskUsed:    uint64(4000 + i),
			DiskTotal:   10000,
		})
	}
	for i := 0; i < 100; i++ {
		repo.records = append(repo.records, sqlite.SystemMetricRecord{
			SampledAt:   base + 180 + int64(i),
			CPU:         50,
			Memory:      60,
			Disk:        70,
			MemoryUsed:  uint64(200 + i),
			MemoryTotal: 9000,
			DiskUsed:    uint64(5000 + i),
			DiskTotal:   11000,
		})
	}

	svc := NewMetricsService(repo, WithMetricsNow(func() time.Time { return now }))
	resp, err := svc.History("6h")
	if err != nil {
		t.Fatalf("history: %v", err)
	}
	if resp.Range != "6h" || resp.IntervalSeconds != 180 {
		t.Fatalf("unexpected range metadata: %+v", resp)
	}
	if len(resp.Points) != 2 {
		t.Fatalf("expected 2 downsampled points, got %d", len(resp.Points))
	}
	first, second := resp.Points[0], resp.Points[1]
	if first.CPU != 10 || first.Memory != 20 || first.Disk != 30 {
		t.Fatalf("unexpected first average: %+v", first)
	}
	if first.MemoryUsed != 199 || first.MemoryTotal != 8000 || first.DiskUsed != 4099 || first.DiskTotal != 10000 {
		t.Fatalf("first bucket must keep latest capacities: %+v", first)
	}
	if second.CPU != 50 || second.Memory != 60 || second.Disk != 70 {
		t.Fatalf("unexpected second average: %+v", second)
	}
	if second.MemoryUsed != 299 || second.MemoryTotal != 9000 || second.DiskUsed != 5099 || second.DiskTotal != 11000 {
		t.Fatalf("second bucket must keep latest capacities: %+v", second)
	}
	if first.Timestamp >= second.Timestamp || first.Time == "" || second.Time == "" {
		t.Fatalf("points must stay chronological with formatted time: %+v", resp.Points)
	}
}

func TestMetricsHistoryDownsamplesTwentyFourHourRange(t *testing.T) {
	base := int64(1699999800) // aligned to 600s buckets
	repo := &fakeMetricsRepo{}
	for i := 0; i < 100; i++ {
		repo.records = append(repo.records, sqlite.SystemMetricRecord{SampledAt: base + int64(i), CPU: 5})
	}
	for i := 0; i < 100; i++ {
		repo.records = append(repo.records, sqlite.SystemMetricRecord{SampledAt: base + 600 + int64(i), CPU: 15})
	}

	svc := NewMetricsService(repo, WithMetricsNow(func() time.Time { return time.Unix(base+1000, 0) }))
	resp, err := svc.History("24h")
	if err != nil {
		t.Fatalf("history: %v", err)
	}
	if resp.IntervalSeconds != 600 {
		t.Fatalf("IntervalSeconds = %d, want 600", resp.IntervalSeconds)
	}
	if len(resp.Points) != 2 || resp.Points[0].CPU != 5 || resp.Points[1].CPU != 15 {
		t.Fatalf("unexpected downsampled points: %+v", resp.Points)
	}
}

func TestMetricsHistoryKeepsRawPointsWithinLimitAndRounds(t *testing.T) {
	now := time.Unix(1_700_000_000, 0)
	repo := &fakeMetricsRepo{records: []sqlite.SystemMetricRecord{
		{SampledAt: now.Add(-2 * time.Minute).Unix(), CPU: 12.346, Memory: 45.678, Disk: 99.994},
		{SampledAt: now.Add(-1 * time.Minute).Unix(), CPU: 20, Memory: 30, Disk: 40},
	}}
	svc := NewMetricsService(repo, WithMetricsNow(func() time.Time { return now }))
	resp, err := svc.History("6h")
	if err != nil {
		t.Fatalf("history: %v", err)
	}
	if resp.IntervalSeconds != 30 {
		t.Fatalf("IntervalSeconds = %d, want 30", resp.IntervalSeconds)
	}
	if len(resp.Points) != 2 {
		t.Fatalf("expected 2 raw points, got %d", len(resp.Points))
	}
	if resp.Points[0].CPU != 12.35 || resp.Points[0].Memory != 45.68 || resp.Points[0].Disk != 99.99 {
		t.Fatalf("expected rounded values, got %+v", resp.Points[0])
	}
	if resp.Points[0].Timestamp >= resp.Points[1].Timestamp {
		t.Fatalf("expected chronological order: %+v", resp.Points)
	}
}
