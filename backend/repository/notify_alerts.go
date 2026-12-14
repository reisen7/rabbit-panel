package repository

import (
	"fmt"
	"time"
)

const maxStoredNotifyAlerts = 500

// NotifyAlertRecord 容器异常告警推送历史记录。
type NotifyAlertRecord struct {
	ID            int64     `json:"id"`
	NodeID        string    `json:"node_id"`
	NodeName      string    `json:"node_name"`
	ContainerID   string    `json:"container_id"`
	ContainerName string    `json:"container_name"`
	EventType     string    `json:"event_type"` // exit_nonzero | unhealthy | restart_storm | recovery
	Title         string    `json:"title"`
	Content       string    `json:"content"`
	Status        string    `json:"status"` // sent | failed
	ErrorMessage  string    `json:"error_message,omitempty"`
	CreatedAt     time.Time `json:"created_at"`
}

// INotifyAlertRepository 告警历史存储接口。
type INotifyAlertRepository interface {
	SaveNotifyAlert(rec *NotifyAlertRecord) (int64, error)
	ListNotifyAlerts(limit int) ([]*NotifyAlertRecord, error)
	ClearNotifyAlerts() error
}

// SaveNotifyAlert 保存一条告警记录并自动滚动裁剪旧记录（最多保留 500 条）。
func (r *SQLiteRepository) SaveNotifyAlert(rec *NotifyAlertRecord) (int64, error) {
	if rec == nil {
		return 0, fmt.Errorf("告警记录不能为空")
	}
	createdAt := rec.CreatedAt
	if createdAt.IsZero() {
		createdAt = time.Now()
	}
	result, err := r.db.Exec(
		`INSERT INTO notify_alerts
			(node_id, node_name, container_id, container_name, event_type, title, content, status, error_message, created_at)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		rec.NodeID, rec.NodeName, rec.ContainerID, rec.ContainerName,
		rec.EventType, rec.Title, rec.Content, rec.Status, rec.ErrorMessage, createdAt,
	)
	if err != nil {
		return 0, fmt.Errorf("保存告警记录失败: %w", err)
	}
	id, _ := result.LastInsertId()

	// 滚动保留最新 maxStoredNotifyAlerts 条，防止低内存/小磁盘设备无限增长
	_, _ = r.db.Exec(
		`DELETE FROM notify_alerts WHERE id NOT IN (
			SELECT id FROM notify_alerts ORDER BY id DESC LIMIT ?
		)`,
		maxStoredNotifyAlerts,
	)
	return id, nil
}

// ListNotifyAlerts 按时间倒序返回最近的告警历史。
func (r *SQLiteRepository) ListNotifyAlerts(limit int) ([]*NotifyAlertRecord, error) {
	if limit <= 0 {
		limit = 50
	}
	if limit > 200 {
		limit = 200
	}
	rows, err := r.db.Query(
		`SELECT id, node_id, node_name, container_id, container_name, event_type, title, content, status, error_message, created_at
		 FROM notify_alerts ORDER BY id DESC LIMIT ?`,
		limit,
	)
	if err != nil {
		return nil, fmt.Errorf("查询告警历史失败: %w", err)
	}
	defer rows.Close()

	list := make([]*NotifyAlertRecord, 0)
	for rows.Next() {
		rec := &NotifyAlertRecord{}
		if err := rows.Scan(
			&rec.ID, &rec.NodeID, &rec.NodeName, &rec.ContainerID, &rec.ContainerName,
			&rec.EventType, &rec.Title, &rec.Content, &rec.Status, &rec.ErrorMessage, &rec.CreatedAt,
		); err != nil {
			return nil, fmt.Errorf("读取告警历史失败: %w", err)
		}
		list = append(list, rec)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return list, nil
}

// ClearNotifyAlerts 清空全部告警历史。
func (r *SQLiteRepository) ClearNotifyAlerts() error {
	if _, err := r.db.Exec(`DELETE FROM notify_alerts`); err != nil {
		return fmt.Errorf("清空告警历史失败: %w", err)
	}
	return nil
}
