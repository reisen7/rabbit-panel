package sqlite

import (
	"fmt"
	"strings"
	"time"
)

const maxStoredAuditLogs = 1000

// AuditLogRecord captures a lightweight, secret-free operation audit event.
type AuditLogRecord struct {
	ID        int64     `json:"id"`
	Actor     string    `json:"actor"`
	Source    string    `json:"source"` // panel | agent | schedule
	NodeID    string    `json:"node_id"`
	Resource  string    `json:"resource"` // container | compose | image | network | volume | schedule | node | ssh | agent | docker | update | auth | system
	Target    string    `json:"target"`
	Action    string    `json:"action"`
	Status    string    `json:"status"` // success | failed
	Detail    string    `json:"detail,omitempty"`
	CreatedAt time.Time `json:"created_at"`
}

// AuditLogFilter narrows audit log queries.
type AuditLogFilter struct {
	Limit    int
	Resource string
	Status   string
	Query    string
}

// IAuditLogRepository is the replaceable SQLite persistence interface for audit logs.
type IAuditLogRepository interface {
	SaveAuditLog(rec *AuditLogRecord) (int64, error)
	ListAuditLogs(filter AuditLogFilter) ([]*AuditLogRecord, error)
	ClearAuditLogs() error
}

func (r *Store) initAuditLogs() error {
	_, err := r.db.Exec(`
		CREATE TABLE IF NOT EXISTS audit_logs (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			actor TEXT NOT NULL DEFAULT '',
			source TEXT NOT NULL DEFAULT 'panel',
			node_id TEXT NOT NULL DEFAULT '',
			resource TEXT NOT NULL,
			target TEXT NOT NULL DEFAULT '',
			action TEXT NOT NULL,
			status TEXT NOT NULL,
			detail TEXT NOT NULL DEFAULT '',
			created_at DATETIME DEFAULT CURRENT_TIMESTAMP
		)`)
	if err != nil {
		return fmt.Errorf("create audit_logs table failed: %w", err)
	}
	_, err = r.db.Exec(`CREATE INDEX IF NOT EXISTS idx_audit_logs_created_at ON audit_logs(created_at DESC)`)
	if err != nil {
		return fmt.Errorf("create audit_logs index failed: %w", err)
	}
	return nil
}

// SaveAuditLog persists one audit entry and rolls retention to the latest 1000 rows.
func (r *Store) SaveAuditLog(rec *AuditLogRecord) (int64, error) {
	if rec == nil {
		return 0, fmt.Errorf("audit log record is required")
	}
	createdAt := rec.CreatedAt
	if createdAt.IsZero() {
		createdAt = time.Now().UTC()
	}
	source := strings.TrimSpace(rec.Source)
	if source == "" {
		source = "panel"
	}
	result, err := r.db.Exec(
		`INSERT INTO audit_logs
			(actor, source, node_id, resource, target, action, status, detail, created_at)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		rec.Actor, source, rec.NodeID, rec.Resource, rec.Target,
		rec.Action, rec.Status, rec.Detail, createdAt,
	)
	if err != nil {
		return 0, fmt.Errorf("save audit log failed: %w", err)
	}
	id, _ := result.LastInsertId()

	_, _ = r.db.Exec(
		`DELETE FROM audit_logs WHERE id NOT IN (
			SELECT id FROM audit_logs ORDER BY id DESC LIMIT ?
		)`,
		maxStoredAuditLogs,
	)
	return id, nil
}

// ListAuditLogs returns recent audit logs in reverse chronological order.
func (r *Store) ListAuditLogs(filter AuditLogFilter) ([]*AuditLogRecord, error) {
	limit := filter.Limit
	if limit <= 0 {
		limit = 100
	}
	if limit > 500 {
		limit = 500
	}

	clauses := make([]string, 0, 3)
	args := make([]any, 0, 6)
	if resource := strings.TrimSpace(filter.Resource); resource != "" && resource != "all" {
		clauses = append(clauses, "resource = ?")
		args = append(args, resource)
	}
	if status := strings.TrimSpace(filter.Status); status != "" && status != "all" {
		clauses = append(clauses, "status = ?")
		args = append(args, status)
	}
	if q := strings.TrimSpace(filter.Query); q != "" {
		like := "%" + q + "%"
		clauses = append(clauses, "(actor LIKE ? OR node_id LIKE ? OR resource LIKE ? OR target LIKE ? OR action LIKE ? OR detail LIKE ?)")
		args = append(args, like, like, like, like, like, like)
	}

	query := `SELECT id, actor, source, node_id, resource, target, action, status, detail, created_at FROM audit_logs`
	if len(clauses) > 0 {
		query += " WHERE " + strings.Join(clauses, " AND ")
	}
	query += " ORDER BY id DESC LIMIT ?"
	args = append(args, limit)

	rows, err := r.db.Query(query, args...)
	if err != nil {
		return nil, fmt.Errorf("list audit logs failed: %w", err)
	}
	defer rows.Close()

	list := make([]*AuditLogRecord, 0)
	for rows.Next() {
		rec := &AuditLogRecord{}
		if err := rows.Scan(
			&rec.ID, &rec.Actor, &rec.Source, &rec.NodeID, &rec.Resource,
			&rec.Target, &rec.Action, &rec.Status, &rec.Detail, &rec.CreatedAt,
		); err != nil {
			return nil, fmt.Errorf("scan audit log failed: %w", err)
		}
		list = append(list, rec)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return list, nil
}

// ClearAuditLogs removes all stored audit records.
func (r *Store) ClearAuditLogs() error {
	if _, err := r.db.Exec(`DELETE FROM audit_logs`); err != nil {
		return fmt.Errorf("clear audit logs failed: %w", err)
	}
	return nil
}
