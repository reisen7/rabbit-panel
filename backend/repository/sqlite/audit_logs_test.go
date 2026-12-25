package sqlite

import (
	"path/filepath"
	"testing"
)

func TestAuditLogSaveFilterAndClear(t *testing.T) {
	store, err := New(filepath.Join(t.TempDir(), "audit.db"))
	if err != nil {
		t.Fatalf("open sqlite: %v", err)
	}
	defer store.Close()

	if _, err := store.SaveAuditLog(&AuditLogRecord{
		Actor:    "admin",
		Source:   "panel",
		NodeID:   "worker-1",
		Resource: "container",
		Target:   "nginx",
		Action:   "action",
		Status:   "success",
		Detail:   "POST /api/containers/action (200)",
	}); err != nil {
		t.Fatalf("save 1: %v", err)
	}
	if _, err := store.SaveAuditLog(&AuditLogRecord{
		Actor:    "admin",
		Source:   "agent",
		NodeID:   "",
		Resource: "compose",
		Target:   "stack-a",
		Action:   "save",
		Status:   "failed",
		Detail:   "POST /api/compose/save (412)",
	}); err != nil {
		t.Fatalf("save 2: %v", err)
	}

	all, err := store.ListAuditLogs(AuditLogFilter{Limit: 10})
	if err != nil {
		t.Fatalf("list all: %v", err)
	}
	if len(all) != 2 || all[0].Resource != "compose" || all[1].Resource != "container" {
		t.Fatalf("unexpected reverse-chronological order: %+v", all)
	}

	filtered, err := store.ListAuditLogs(AuditLogFilter{Resource: "container", Status: "success", Query: "nginx"})
	if err != nil {
		t.Fatalf("list filtered: %v", err)
	}
	if len(filtered) != 1 || filtered[0].Target != "nginx" {
		t.Fatalf("unexpected filtered records: %+v", filtered)
	}

	if err := store.ClearAuditLogs(); err != nil {
		t.Fatalf("clear: %v", err)
	}
	after, err := store.ListAuditLogs(AuditLogFilter{})
	if err != nil || len(after) != 0 {
		t.Fatalf("expected empty after clear, got %d err=%v", len(after), err)
	}
}
