package audit

import (
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"

	"rabbit-panel/config"
	"rabbit-panel/repository/sqlite"
	"rabbit-panel/router/respond"
)

type handlers struct {
	app *config.App
}

// Register mounts user-authenticated audit log endpoints under /api.
func Register(api *gin.RouterGroup, app *config.App) {
	r := handlers{app: app}
	api.GET("/audit/logs", r.handleList)
	api.DELETE("/audit/logs", r.handleClear)
}

func (r *handlers) handleList(c *gin.Context) {
	if r.app == nil || r.app.AuditRepo == nil {
		c.JSON(http.StatusOK, []*sqlite.AuditLogRecord{})
		return
	}
	limit, _ := strconv.Atoi(c.DefaultQuery("limit", "100"))
	records, err := r.app.AuditRepo.ListAuditLogs(sqlite.AuditLogFilter{
		Limit:    limit,
		Resource: c.Query("resource"),
		Status:   c.Query("status"),
		Query:    c.Query("q"),
	})
	if err != nil {
		respond.Error(c, http.StatusInternalServerError, err.Error())
		return
	}
	c.JSON(http.StatusOK, records)
}

func (r *handlers) handleClear(c *gin.Context) {
	if r.app == nil || r.app.AuditRepo == nil {
		c.JSON(http.StatusOK, gin.H{"status": "success"})
		return
	}
	if err := r.app.AuditRepo.ClearAuditLogs(); err != nil {
		respond.Error(c, http.StatusInternalServerError, err.Error())
		return
	}
	c.JSON(http.StatusOK, gin.H{"status": "success"})
}

func isMutatingMethod(method string) bool {
	switch method {
	case http.MethodPost, http.MethodPut, http.MethodDelete, http.MethodPatch:
		return true
	default:
		return false
	}
}

// RecordRequest logs a mutating API operation using only route metadata and
// safe query/header identifiers—never storing request bodies or secrets.
// Proxied Master mutations call this after forwarding to the target Worker,
// because node.Proxy aborts the chain before route-group Recorder runs.
func RecordRequest(app *config.App, c *gin.Context, actor, nodeID, method, path string) {
	if !isMutatingMethod(method) {
		return
	}
	if strings.HasPrefix(path, "/api/audit/") {
		return
	}
	if app == nil || app.AuditRepo == nil {
		return
	}
	// Skip unauthenticated rejections (401) so noisy probes do not flood audit logs.
	statusCode := c.Writer.Status()
	if statusCode == http.StatusUnauthorized {
		return
	}

	resource, action := classifyAuditRoute(method, path)
	if resource == "" {
		return
	}
	actor = strings.TrimSpace(actor)
	if actor == "" {
		actor = "system"
	}
	source := "panel"
	if resource == "agent" {
		source = "agent"
	}
	status := "success"
	if statusCode >= http.StatusBadRequest {
		status = "failed"
	}
	target := extractSafeTarget(c, path)

	_, _ = app.AuditRepo.SaveAuditLog(&sqlite.AuditLogRecord{
		Actor:     actor,
		Source:    source,
		NodeID:    strings.TrimSpace(nodeID),
		Resource:  resource,
		Target:    target,
		Action:    action,
		Status:    status,
		Detail:    fmt.Sprintf("%s %s (%d)", method, path, statusCode),
		CreatedAt: time.Now().UTC(),
	})
}

// Recorder logs mutating API operations (POST/PUT/DELETE/PATCH). Non-mutating
// requests and audit endpoints short-circuit before running downstream handlers.
func Recorder(app *config.App) gin.HandlerFunc {
	return func(c *gin.Context) {
		method := c.Request.Method
		if !isMutatingMethod(method) {
			c.Next()
			return
		}
		path := c.Request.URL.Path
		if strings.HasPrefix(path, "/api/audit/") {
			c.Next()
			return
		}

		c.Next()

		RecordRequest(app, c, c.GetString("username"), c.GetHeader("X-Target-Node"), method, path)
	}
}

func classifyAuditRoute(method, path string) (resource, action string) {
	trimmed := strings.TrimPrefix(path, "/api/")
	trimmed = strings.Trim(trimmed, "/")
	if trimmed == "" {
		return "", ""
	}
	parts := strings.Split(trimmed, "/")
	head := parts[0]
	tail := ""
	if len(parts) > 1 {
		tail = strings.Join(parts[1:], "/")
	}

	switch head {
	case "containers":
		return "container", fallbackAction(tail, method)
	case "compose":
		return "compose", fallbackAction(tail, method)
	case "images":
		return "image", fallbackAction(tail, method)
	case "networks":
		return "network", fallbackAction(tail, method)
	case "volumes":
		return "volume", fallbackAction(tail, method)
	case "schedules":
		return "schedule", fallbackAction(tail, method)
	case "nodes":
		return "node", fallbackAction(tail, method)
	case "ssh":
		return "ssh", fallbackAction(tail, method)
	case "agent":
		if tail == "chat" || tail == "confirm" || tail == "config" || tail == "history" || tail == "diagnose" {
			return "agent", fallbackAction(tail, method)
		}
		return "agent", fallbackAction(tail, method)
	case "docker", "registries":
		return "docker", fallbackAction(head+"/"+tail, method)
	case "update":
		return "update", fallbackAction(tail, method)
	case "notify":
		return "notify", fallbackAction(tail, method)
	case "auth":
		return "auth", fallbackAction(tail, method)
	case "wechat":
		return "wechat", fallbackAction(tail, method)
	default:
		return "system", fallbackAction(trimmed, method)
	}
}

func fallbackAction(tail, method string) string {
	tail = strings.Trim(tail, "/")
	if tail != "" {
		return tail
	}
	return strings.ToLower(method)
}

// extractSafeTarget only inspects allowlisted non-secret path params and query keys.
func extractSafeTarget(c *gin.Context, path string) string {
	for _, param := range []string{"id", "name", "project"} {
		if val := strings.TrimSpace(c.Param(param)); val != "" {
			return truncateTarget(val)
		}
	}
	for _, key := range []string{"id", "project", "name", "container_id", "path"} {
		if val := strings.TrimSpace(c.Query(key)); val != "" {
			return truncateTarget(val)
		}
	}
	parts := strings.Split(strings.Trim(strings.TrimPrefix(path, "/api/"), "/"), "/")
	if len(parts) >= 2 {
		return truncateTarget(parts[len(parts)-1])
	}
	return ""
}

func truncateTarget(val string) string {
	if len(val) > 120 {
		return val[:120]
	}
	return val
}
