package sqlite

import (
	"path/filepath"
	"testing"
)

func newMetricsTestStore(t *testing.T) *Store {
	t.Helper()
	store, err := New(filepath.Join(t.TempDir(), "metrics.db"))
	if err != nil {
		t.Fatalf("open sqlite: %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })
	return store
}

func TestSystemMetricsInsertAndChronologicalQuery(t *testing.T) {
	store := newMetricsTestStore(t)

	records := []SystemMetricRecord{
		{SampledAt: 300, CPU: 30, Memory: 50, MemoryUsed: 3000, MemoryTotal: 8000, Disk: 60, DiskUsed: 6000, DiskTotal: 10000},
		{SampledAt: 100, CPU: 10, Memory: 30, MemoryUsed: 1000, MemoryTotal: 8000, Disk: 40, DiskUsed: 4000, DiskTotal: 10000},
		{SampledAt: 200, CPU: 20, Memory: 40, MemoryUsed: 2000, MemoryTotal: 8000, Disk: 50, DiskUsed: 5000, DiskTotal: 10000},
	}
	for _, rec := range records {
		if err := store.InsertSystemMetric(rec); err != nil {
			t.Fatalf("insert %d: %v", rec.SampledAt, err)
		}
	}

	all, err := store.ListSystemMetrics(0, 0)
	if err != nil {
		t.Fatalf("list all: %v", err)
	}
	if len(all) != 3 {
		t.Fatalf("expected 3 records, got %d", len(all))
	}
	for i, wantAt := range []int64{100, 200, 300} {
		if all[i].SampledAt != wantAt {
			t.Fatalf("record %d sampled_at = %d, want %d", i, all[i].SampledAt, wantAt)
		}
	}
	if all[2].CPU != 30 || all[2].MemoryUsed != 3000 || all[2].MemoryTotal != 8000 ||
		all[2].Disk != 60 || all[2].DiskUsed != 6000 || all[2].DiskTotal != 10000 {
		t.Fatalf("unexpected record values: %+v", all[2])
	}

	since, err := store.ListSystemMetrics(150, 0)
	if err != nil {
		t.Fatalf("list since: %v", err)
	}
	if len(since) != 2 || since[0].SampledAt != 200 || since[1].SampledAt != 300 {
		t.Fatalf("unexpected since query: %+v", since)
	}

	limited, err := store.ListSystemMetrics(0, 2)
	if err != nil {
		t.Fatalf("list limited: %v", err)
	}
	if len(limited) != 2 || limited[0].SampledAt != 100 || limited[1].SampledAt != 200 {
		t.Fatalf("unexpected limited query: %+v", limited)
	}
}

func TestSystemMetricsPruneBeforeCutoff(t *testing.T) {
	store := newMetricsTestStore(t)

	for _, at := range []int64{100, 200, 300} {
		if err := store.InsertSystemMetric(SystemMetricRecord{SampledAt: at}); err != nil {
			t.Fatalf("insert %d: %v", at, err)
		}
	}

	deleted, err := store.PruneSystemMetricsBefore(200)
	if err != nil {
		t.Fatalf("prune: %v", err)
	}
	if deleted != 1 {
		t.Fatalf("deleted = %d, want 1", deleted)
	}

	remaining, err := store.ListSystemMetrics(0, 0)
	if err != nil {
		t.Fatalf("list remaining: %v", err)
	}
	if len(remaining) != 2 || remaining[0].SampledAt != 200 || remaining[1].SampledAt != 300 {
		t.Fatalf("unexpected remaining records: %+v", remaining)
	}

	deleted, err = store.PruneSystemMetricsBefore(100)
	if err != nil {
		t.Fatalf("prune empty: %v", err)
	}
	if deleted != 0 {
		t.Fatalf("deleted = %d, want 0", deleted)
	}
}

func TestSystemMetricsEmptyResultIsNonNil(t *testing.T) {
	store := newMetricsTestStore(t)

	list, err := store.ListSystemMetrics(0, 10)
	if err != nil {
		t.Fatalf("list empty: %v", err)
	}
	if list == nil {
		t.Fatal("expected non-nil empty slice")
	}
	if len(list) != 0 {
		t.Fatalf("expected empty result, got %d", len(list))
	}
}
