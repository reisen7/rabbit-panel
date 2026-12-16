package sqlite

import (
	"time"
)

// SessionRecord 会话记录
type SessionRecord struct {
	Username           string
	ExpiresAt          time.Time
	NeedChangePassword bool
}

// GetSession 获取会话
func (r *Store) GetSession(token string) (*SessionRecord, bool) {
	r.sessionMutex.RLock()
	defer r.sessionMutex.RUnlock()
	session, exists := r.sessions[token]
	return session, exists
}

// SetSession 设置会话
func (r *Store) SetSession(token string, session *SessionRecord) {
	r.sessionMutex.Lock()
	r.sessions[token] = session
	r.sessionMutex.Unlock()
}

// DeleteSession 删除会话
func (r *Store) DeleteSession(token string) {
	r.sessionMutex.Lock()
	delete(r.sessions, token)
	r.sessionMutex.Unlock()
}
