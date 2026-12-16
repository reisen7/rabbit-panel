package sqlite

import (
	"time"
)

// ChatHistoryRecord 聊天历史记录
type ChatHistoryRecord struct {
	ID        int64     `json:"id"`
	Role      string    `json:"role"`
	Content   string    `json:"content"`
	CreatedAt time.Time `json:"created_at"`
}

// SaveChatMessage 保存聊天消息
func (r *Store) SaveChatMessage(role, content string) error {
	_, err := r.db.Exec(
		"INSERT INTO chat_messages (role, content, created_at) VALUES (?, ?, ?)",
		role, content, time.Now(),
	)
	return err
}

// GetChatHistory 获取聊天历史：取最近的 limit 条，按时间正序返回
func (r *Store) GetChatHistory(limit int) ([]ChatHistoryRecord, error) {
	rows, err := r.db.Query(
		"SELECT id, role, content, created_at FROM chat_messages ORDER BY id DESC LIMIT ?",
		limit,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var records []ChatHistoryRecord
	for rows.Next() {
		var rec ChatHistoryRecord
		if err := rows.Scan(&rec.ID, &rec.Role, &rec.Content, &rec.CreatedAt); err != nil {
			return nil, err
		}
		records = append(records, rec)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	// DESC 取出后反转为正序，保持调用方看到的仍是时间升序
	for i, j := 0, len(records)-1; i < j; i, j = i+1, j-1 {
		records[i], records[j] = records[j], records[i]
	}
	return records, nil
}

// CleanupOldMessages 清理旧消息
func (r *Store) CleanupOldMessages(olderThan time.Duration) (int64, error) {
	cutoff := time.Now().Add(-olderThan)
	result, err := r.db.Exec("DELETE FROM chat_messages WHERE created_at < ?", cutoff)
	if err != nil {
		return 0, err
	}
	return result.RowsAffected()
}

// ClearChatHistory 清空聊天历史
func (r *Store) ClearChatHistory() error {
	_, err := r.db.Exec("DELETE FROM chat_messages")
	return err
}
