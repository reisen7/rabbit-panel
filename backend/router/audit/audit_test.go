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
