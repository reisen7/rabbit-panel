package audit_test

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"

	"rabbit-panel/config"
	"rabbit-panel/repository/sqlite"
	"rabbit-panel/router/audit"
)

func TestAuditRecorderCapturesMutationsWithoutSecretsAndListsClears(t *testing.T) {
	gin.SetMode(gin.TestMode)
	store, err := sqlite.New(filepath.Join(t.TempDir(), "audit-router.db"))
	if err != nil {
		t.Fatalf("open sqlite: %v", err)
	}
	defer store.Close()

	app := &config.App{SQLiteRepo: store, AuditRepo: store}
	engine := gin.New()
	api := engine.Group("/api", func(c *gin.Context) {
		c.Set("username", "admin")
		c.Next()
	}, audit.Recorder(app))
	audit.Register(api, app)
	api.POST("/containers/action", func(c *gin.Context) {
		c.JSON(http.StatusOK, gin.H{"status": "ok"})
	})
	api.GET("/containers", func(c *gin.Context) {
		c.JSON(http.StatusOK, []string{})
	})

	// GET should not be recorded.
	reqGet := httptest.NewRequest(http.MethodGet, "/api/containers", nil)
	recGet := httptest.NewRecorder()
	engine.ServeHTTP(recGet, reqGet)

	// POST with a secret in body must record metadata ONLY, never the body secret.
	secretBody := `{"container_id":"web1","password":"SUPER_SECRET_PASSWORD_999"}`
	reqPost := httptest.NewRequest(http.MethodPost, "/api/containers/action?id=web1", bytes.NewBufferString(secretBody))
	reqPost.Header.Set("X-Target-Node", "worker-2")
	recPost := httptest.NewRecorder()
	engine.ServeHTTP(recPost, reqPost)
	if recPost.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d", recPost.Code)
	}

	// Query audit logs via API.
	reqList := httptest.NewRequest(http.MethodGet, "/api/audit/logs?resource=container", nil)
	recList := httptest.NewRecorder()
	engine.ServeHTTP(recList, reqList)
	if recList.Code != http.StatusOK {
		t.Fatalf("list status = %d", recList.Code)
	}
	if strings.Contains(recList.Body.String(), "SUPER_SECRET_PASSWORD_999") {
		t.Fatalf("audit log leaked request body secret: %s", recList.Body.String())
	}

	var records []sqlite.AuditLogRecord
	if err := json.Unmarshal(recList.Body.Bytes(), &records); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if len(records) != 1 {
		t.Fatalf("expected 1 audit record, got %d", len(records))
	}
	if records[0].Actor != "admin" || records[0].NodeID != "worker-2" || records[0].Resource != "container" || records[0].Target != "web1" || records[0].Status != "success" {
		t.Fatalf("unexpected audit record: %+v", records[0])
	}

	// Clear audit logs via API (and DELETE /api/audit/logs itself must NOT re-record).
	reqDel := httptest.NewRequest(http.MethodDelete, "/api/audit/logs", nil)
	recDel := httptest.NewRecorder()
	engine.ServeHTTP(recDel, reqDel)
	if recDel.Code != http.StatusOK {
		t.Fatalf("delete status = %d", recDel.Code)
	}
	after, err := store.ListAuditLogs(sqlite.AuditLogFilter{})
	if err != nil || len(after) != 0 {
		t.Fatalf("expected 0 records after clear, got %d err=%v", len(after), err)
	}
}

func TestAuditRecorderCapturesPatchScheduleToggle(t *testing.T) {
	gin.SetMode(gin.TestMode)
	store, err := sqlite.New(filepath.Join(t.TempDir(), "audit-patch.db"))
	if err != nil {
		t.Fatalf("open sqlite: %v", err)
	}
	defer store.Close()

	app := &config.App{SQLiteRepo: store, AuditRepo: store}
	engine := gin.New()
	engine.Use(func(c *gin.Context) {
		c.Set("username", "admin")
		c.Next()
	})
	api := engine.Group("/api", audit.Recorder(app))
	api.PATCH("/schedules/:id", func(c *gin.Context) {
		c.JSON(http.StatusOK, gin.H{"status": "ok"})
	})

	req := httptest.NewRequest(http.MethodPatch, "/api/schedules/7", bytes.NewBufferString(`{"enabled":false}`))
	req.Header.Set("X-Target-Node", "worker-3")
	rec := httptest.NewRecorder()
	engine.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d", rec.Code)
	}

	records, err := store.ListAuditLogs(sqlite.AuditLogFilter{})
	if err != nil {
		t.Fatalf("list audit logs: %v", err)
	}
	if len(records) != 1 {
		t.Fatalf("expected 1 audit record, got %d", len(records))
	}
	got := records[0]
	if got.Actor != "admin" || got.NodeID != "worker-3" || got.Resource != "schedule" || got.Target != "7" || got.Status != "success" {
		t.Fatalf("unexpected audit record: %+v", got)
	}
	if got.Detail != "PATCH /api/schedules/7 (200)" {
		t.Fatalf("unexpected audit detail: %q", got.Detail)
	}
}

func TestRecordRequestSharedHelperRules(t *testing.T) {
	gin.SetMode(gin.TestMode)
	store, err := sqlite.New(filepath.Join(t.TempDir(), "audit-helper.db"))
	if err != nil {
		t.Fatalf("open sqlite: %v", err)
	}
	defer store.Close()

	app := &config.App{SQLiteRepo: store, AuditRepo: store}
	engine := gin.New()
	engine.GET("/api/containers", func(c *gin.Context) {
		c.Status(http.StatusOK)
		audit.RecordRequest(app, c, "admin", "worker-1", http.MethodGet, "/api/containers")
	})
	engine.DELETE("/api/audit/logs", func(c *gin.Context) {
		c.Status(http.StatusOK)
		audit.RecordRequest(app, c, "admin", "worker-1", http.MethodDelete, "/api/audit/logs")
	})
	engine.POST("/api/containers/action", func(c *gin.Context) {
		c.Status(http.StatusUnauthorized)
		audit.RecordRequest(app, c, "admin", "worker-1", http.MethodPost, "/api/containers/action")
	})
	engine.PUT("/api/containers/nil-app", func(c *gin.Context) {
		c.Status(http.StatusOK)
		audit.RecordRequest(nil, c, "admin", "worker-1", http.MethodPut, "/api/containers/nil-app")
	})
	engine.POST("/api/agent/chat", func(c *gin.Context) {
		c.Status(http.StatusInternalServerError)
		audit.RecordRequest(app, c, "", "worker-9", http.MethodPost, "/api/agent/chat")
	})

	for _, req := range []*http.Request{
		httptest.NewRequest(http.MethodGet, "/api/containers", nil),
		httptest.NewRequest(http.MethodDelete, "/api/audit/logs", nil),
		httptest.NewRequest(http.MethodPost, "/api/containers/action", nil),
		httptest.NewRequest(http.MethodPut, "/api/containers/nil-app", nil),
	} {
		rec := httptest.NewRecorder()
		engine.ServeHTTP(rec, req)
	}

	before, err := store.ListAuditLogs(sqlite.AuditLogFilter{})
	if err != nil {
		t.Fatalf("list audit logs: %v", err)
	}
	if len(before) != 0 {
		t.Fatalf("skipped requests must not write audit records, got %d: %+v", len(before), before)
	}

	rec := httptest.NewRecorder()
	engine.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/agent/chat", nil))
	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("expected 500, got %d", rec.Code)
	}

	records, err := store.ListAuditLogs(sqlite.AuditLogFilter{})
	if err != nil {
		t.Fatalf("list audit logs: %v", err)
	}
	if len(records) != 1 {
		t.Fatalf("expected 1 audit record, got %d", len(records))
	}
	got := records[0]
	if got.Actor != "system" || got.Source != "agent" || got.NodeID != "worker-9" || got.Resource != "agent" || got.Action != "chat" || got.Status != "failed" {
		t.Fatalf("unexpected audit record: %+v", got)
	}
	if got.Detail != "POST /api/agent/chat (500)" {
		t.Fatalf("unexpected audit detail: %q", got.Detail)
	}
}
