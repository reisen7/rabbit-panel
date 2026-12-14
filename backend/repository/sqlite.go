package repository

import (
	"strings"
	"database/sql"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"sync"
	"time"

	"golang.org/x/crypto/bcrypt"
	_ "modernc.org/sqlite"
)

// IAuthRepository 认证数据访问接口
type IAuthRepository interface {
	// User operations
	CreateUser(username, password string) error
	CreateUserWithFlags(username, passwordHash string, needChangePassword bool) error
	GetUser(username string) (*UserRecord, error)
	GetUserByID(id int) (*UserRecord, error)
	GetAllUsers() ([]*UserRecord, error)
	UpdatePassword(username, newPasswordHash string) error
	VerifyPassword(userID int, password string) error
	ChangePassword(username, oldPassword, newPassword string) error
	UserExists() (bool, error)

	// Session operations
	GetSession(token string) (*SessionRecord, bool)
	SetSession(token string, session *SessionRecord)
	DeleteSession(token string)

	// Chat history operations
	SaveChatMessage(role, content string) error
	GetChatHistory(limit int) ([]ChatHistoryRecord, error)
	CleanupOldMessages(olderThan time.Duration) (int64, error)
	ClearChatHistory() error
}

// UserRecord 用户记录
type UserRecord struct {
	ID                  int
	Username            string
	PasswordHash        string
	NeedChangePassword bool
	CreatedAt           time.Time
	UpdatedAt           time.Time
}

// SessionRecord 会话记录
type SessionRecord struct {
	Username            string
	ExpiresAt           time.Time
	NeedChangePassword bool
}

// ChatHistoryRecord 聊天历史记录
type ChatHistoryRecord struct {
	ID        int64     `json:"id"`
	Role      string    `json:"role"`
	Content   string    `json:"content"`
	CreatedAt time.Time `json:"created_at"`
}

// SQLiteRepository SQLite 数据库实现
type SQLiteRepository struct {
	db           *sql.DB
	dataDir      string
	sessions     map[string]*SessionRecord
	sessionMutex sync.RWMutex
}

// NewSQLiteRepository 创建 SQLite 仓库实例
func NewSQLiteRepository(dbPath string) (*SQLiteRepository, error) {
	// 数据目录随 dbPath 走（生产为 ./data），测试可指向临时目录完全隔离
	dir := filepath.Dir(dbPath)
	if err := os.MkdirAll(dir, 0700); err != nil {
		return nil, fmt.Errorf("创建数据目录失败: %w", err)
	}

	db, err := sql.Open("sqlite", dbPath)
	if err != nil {
		return nil, fmt.Errorf("打开数据库失败: %w", err)
	}
	// SQLite 单写者模型：限制连接池为单连接并开启 WAL / busy_timeout，
	// 防止多模块并发写入触发 SQLITE_BUSY。
	db.SetMaxOpenConns(1)
	db.SetMaxIdleConns(1)
	db.SetConnMaxLifetime(0)

	for _, pragma := range []string{
		"PRAGMA journal_mode=WAL;",
		"PRAGMA busy_timeout=5000;",
		"PRAGMA synchronous=NORMAL;",
		"PRAGMA foreign_keys=ON;",
	} {
		if _, err := db.Exec(pragma); err != nil {
			db.Close()
			return nil, fmt.Errorf("配置 SQLite 失败 (%s): %w", pragma, err)
		}
	}

	repo := &SQLiteRepository{
		db:       db,
		dataDir:  dir,
		sessions: make(map[string]*SessionRecord),
	}

	if err := repo.initTables(); err != nil {
		db.Close()
		return nil, err
	}
	_ = os.Chmod(dbPath, 0600)
	_ = os.Chmod(dbPath+"-wal", 0600)
	_ = os.Chmod(dbPath+"-shm", 0600)

	return repo, nil
}

// initTables 初始化数据库表
func (r *SQLiteRepository) initTables() error {
	// Users table
	_, err := r.db.Exec(`
		CREATE TABLE IF NOT EXISTS users (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			username TEXT UNIQUE NOT NULL,
			password_hash TEXT NOT NULL,
			need_change_password INTEGER DEFAULT 1,
			created_at DATETIME DEFAULT CURRENT_TIMESTAMP,
			updated_at DATETIME DEFAULT CURRENT_TIMESTAMP
		)`)
	if err != nil {
		return fmt.Errorf("创建用户表失败: %w", err)
	}

	// Chat history table
	_, err = r.db.Exec(`
		CREATE TABLE IF NOT EXISTS chat_messages (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			role TEXT NOT NULL,
			content TEXT NOT NULL,
			created_at DATETIME DEFAULT CURRENT_TIMESTAMP
		)`)
	if err != nil {
		return fmt.Errorf("创建聊天记录表失败: %w", err)
	}

	// SSH credentials table
	_, err = r.db.Exec(`
		CREATE TABLE IF NOT EXISTS ssh_credentials (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			node_id TEXT NOT NULL,
			host TEXT NOT NULL,
			port INTEGER NOT NULL DEFAULT 22,
			username TEXT NOT NULL,
			password_enc TEXT NOT NULL,
			created_at DATETIME DEFAULT CURRENT_TIMESTAMP
		)`)
	if err != nil {
		return fmt.Errorf("创建 SSH 凭证表失败: %w", err)
	}

	// SSH known hosts table (TOFU host key pinning)
	_, err = r.db.Exec(`
		CREATE TABLE IF NOT EXISTS ssh_known_hosts (
			host TEXT NOT NULL,
			port INTEGER NOT NULL DEFAULT 22,
			key_type TEXT NOT NULL,
			public_key TEXT NOT NULL,
			fingerprint TEXT NOT NULL,
			created_at DATETIME DEFAULT CURRENT_TIMESTAMP,
			updated_at DATETIME DEFAULT CURRENT_TIMESTAMP,
			PRIMARY KEY (host, port)
		)`)
	if err != nil {
		return fmt.Errorf("创建 SSH 主机密钥表失败: %w", err)
	}

	// Image favorites table
	_, err = r.db.Exec(`
		CREATE TABLE IF NOT EXISTS image_favorites (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			repository_name TEXT NOT NULL,
			registry TEXT NOT NULL DEFAULT '',
			pull_domain TEXT NOT NULL DEFAULT '',
			tag TEXT NOT NULL DEFAULT 'latest',
			description TEXT NOT NULL DEFAULT '',
			logo_url TEXT NOT NULL DEFAULT '',
			pull_count INTEGER NOT NULL DEFAULT 0,
			star_count INTEGER NOT NULL DEFAULT 0,
			is_official INTEGER NOT NULL DEFAULT 0,
			created_at DATETIME DEFAULT CURRENT_TIMESTAMP,
			UNIQUE(repository_name, tag)
		)`)
	if err != nil {
		return fmt.Errorf("创建镜像收藏表失败: %w", err)
	}

	// Notify alerts history table
	_, err = r.db.Exec(`
		CREATE TABLE IF NOT EXISTS notify_alerts (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			node_id TEXT NOT NULL DEFAULT '',
			node_name TEXT NOT NULL DEFAULT '',
			container_id TEXT NOT NULL DEFAULT '',
			container_name TEXT NOT NULL,
			event_type TEXT NOT NULL,
			title TEXT NOT NULL,
			content TEXT NOT NULL,
			status TEXT NOT NULL,
			error_message TEXT NOT NULL DEFAULT '',
			created_at DATETIME DEFAULT CURRENT_TIMESTAMP
		)`)
	if err != nil {
		return fmt.Errorf("创建告警历史表失败: %w", err)
	}
	_, err = r.db.Exec(`CREATE INDEX IF NOT EXISTS idx_notify_alerts_created_at ON notify_alerts(created_at DESC)`)
	if err != nil {
		return fmt.Errorf("创建告警历史索引失败: %w", err)
	}

	return nil
}

// === User Operations ===

// CreateUser 创建用户
func (r *SQLiteRepository) CreateUser(username, password string) error {
	hashedPassword, err := bcrypt.GenerateFromPassword([]byte(password), bcrypt.DefaultCost)
	if err != nil {
		return fmt.Errorf("生成密码哈希失败: %w", err)
	}
	_, err = r.db.Exec(
		"INSERT INTO users (username, password_hash, need_change_password) VALUES (?, ?, ?)",
		username, string(hashedPassword), 0,
	)
	return err
}

// CreateUserWithFlags 以指定哈希与改密标记创建用户，供首次启动引导使用。
func (r *SQLiteRepository) CreateUserWithFlags(username, passwordHash string, needChangePassword bool) error {
	flag := 0
	if needChangePassword {
		flag = 1
	}
	_, err := r.db.Exec(
		"INSERT INTO users (username, password_hash, need_change_password) VALUES (?, ?, ?)",
		username, passwordHash, flag,
	)
	return err
}

// GetUser 获取用户
func (r *SQLiteRepository) GetUser(username string) (*UserRecord, error) {
	var user UserRecord
	var needChangePassword int
	err := r.db.QueryRow(
		"SELECT id, username, password_hash, need_change_password, created_at, updated_at FROM users WHERE username = ?",
		username,
	).Scan(&user.ID, &user.Username, &user.PasswordHash, &needChangePassword, &user.CreatedAt, &user.UpdatedAt)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	user.NeedChangePassword = needChangePassword == 1
	return &user, nil
}

// UpdatePassword 更新密码
func (r *SQLiteRepository) UpdatePassword(username, newPasswordHash string) error {
	_, err := r.db.Exec(
		"UPDATE users SET password_hash = ?, need_change_password = 0, updated_at = CURRENT_TIMESTAMP WHERE username = ?",
		newPasswordHash, username,
	)
	if err != nil {
		return err
	}
	// 密码一经修改，初始密码即刻作废，备份文件里不再保留这条明文凭证。
	// 清理失败不影响改密结果，仅留一条警告。
	if err := removeInitialPasswordBackup(r.dataDir); err != nil {
		log.Printf("警告: 清理初始密码备份失败（%v），请手动检查 %s", err, filepath.Join(r.dataDir, "secrets.env"))
	}
	return nil
}

// initialAdminPasswordKey 与 config 包引导逻辑约定写入 secrets.env 的键名。
const initialAdminPasswordKey = "INITIAL_ADMIN_PASSWORD"

// removeInitialPasswordBackup 从 dataDir/secrets.env 中剔除初始密码行。
// 文件或键不存在视为成功（无需清理）；重写用临时文件 + 重命名保证原子性。
func removeInitialPasswordBackup(dataDir string) error {
	path := filepath.Join(dataDir, "secrets.env")
	raw, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return err
	}

	var kept []string
	found := false
	for _, line := range strings.Split(strings.ReplaceAll(string(raw), "\r\n", "\n"), "\n") {
		key, _, ok := strings.Cut(strings.TrimSpace(line), "=")
		if ok && key == initialAdminPasswordKey {
			found = true
			continue
		}
		kept = append(kept, line)
	}
	if !found {
		return nil
	}

	// 末尾保留单个换行，剔除 Split 产生的空尾巴行
	content := strings.TrimRight(strings.Join(kept, "\n"), "\n")
	if content != "" {
		content += "\n"
	}

	tmp, err := os.CreateTemp(dataDir, "secrets.env.*.tmp")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	defer os.Remove(tmpName) // 重命名后是空操作
	if _, err := tmp.WriteString(content); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Chmod(tmpName, 0600); err != nil {
		return err
	}
	return os.Rename(tmpName, path)
}

// UserExists 检查用户是否存在
func (r *SQLiteRepository) UserExists() (bool, error) {
	var count int
	err := r.db.QueryRow("SELECT COUNT(*) FROM users").Scan(&count)
	return count > 0, err
}

// VerifyPassword 验证用户密码
func (r *SQLiteRepository) VerifyPassword(userID int, password string) error {
	var hash string
	err := r.db.QueryRow("SELECT password_hash FROM users WHERE id = ?", userID).Scan(&hash)
	if err != nil {
		return fmt.Errorf("用户不存在")
	}
	return bcrypt.CompareHashAndPassword([]byte(hash), []byte(password))
}

// ChangePassword 修改用户密码
func (r *SQLiteRepository) ChangePassword(username, oldPassword, newPassword string) error {
	// Get user
	user, err := r.GetUser(username)
	if err != nil || user == nil {
		return fmt.Errorf("用户不存在")
	}

	// Verify old password (if not first time)
	var needChangePassword bool
	var hash string
	err = r.db.QueryRow("SELECT password_hash, need_change_password FROM users WHERE username = ?", username).Scan(&hash, &needChangePassword)
	if err != nil {
		return fmt.Errorf("查询用户失败")
	}

	// 始终校验旧密码：need_change_password 状态的 token 被盗时，
	// 攻击者无法直接设新密码把合法用户永久锁在门外（24h token 过期后仍能恢复）。
	// 首次改密场景用户刚用旧密码登录过，知道旧密码（默认 admin）。
	if err = bcrypt.CompareHashAndPassword([]byte(hash), []byte(oldPassword)); err != nil {
		return fmt.Errorf("旧密码错误")
	}

	// 密码强度下限：「强制改密」的安全收益不能被弱密码抵消
	if len(newPassword) < 8 {
		return fmt.Errorf("新密码长度至少 8 位")
	}
	if newPassword == username {
		return fmt.Errorf("新密码不能与用户名相同")
	}
	if strings.TrimSpace(newPassword) == "" {
		return fmt.Errorf("新密码不能为空白字符")
	}

	// Generate new hash
	newHash, err := bcrypt.GenerateFromPassword([]byte(newPassword), bcrypt.DefaultCost)
	if err != nil {
		return fmt.Errorf("生成密码哈希失败")
	}

	return r.UpdatePassword(username, string(newHash))
}

// GetUserByID 根据ID获取用户
func (r *SQLiteRepository) GetUserByID(id int) (*UserRecord, error) {
	var user UserRecord
	var needChangePassword int
	err := r.db.QueryRow(
		"SELECT id, username, password_hash, need_change_password, created_at, updated_at FROM users WHERE id = ?",
		id,
	).Scan(&user.ID, &user.Username, &user.PasswordHash, &needChangePassword, &user.CreatedAt, &user.UpdatedAt)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	user.NeedChangePassword = needChangePassword == 1
	return &user, nil
}

// GetAllUsers 获取所有用户
func (r *SQLiteRepository) GetAllUsers() ([]*UserRecord, error) {
	rows, err := r.db.Query("SELECT id, username, password_hash, need_change_password, created_at, updated_at FROM users")
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var users []*UserRecord
	for rows.Next() {
		var user UserRecord
		var needChangePassword int
		if err := rows.Scan(&user.ID, &user.Username, &user.PasswordHash, &needChangePassword, &user.CreatedAt, &user.UpdatedAt); err != nil {
			return nil, err
		}
		user.NeedChangePassword = needChangePassword == 1
		users = append(users, &user)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return users, nil
}

// === Session Operations ===

// GetSession 获取会话
func (r *SQLiteRepository) GetSession(token string) (*SessionRecord, bool) {
	r.sessionMutex.RLock()
	defer r.sessionMutex.RUnlock()
	session, exists := r.sessions[token]
	return session, exists
}

// SetSession 设置会话
func (r *SQLiteRepository) SetSession(token string, session *SessionRecord) {
	r.sessionMutex.Lock()
	r.sessions[token] = session
	r.sessionMutex.Unlock()
}

// DeleteSession 删除会话
func (r *SQLiteRepository) DeleteSession(token string) {
	r.sessionMutex.Lock()
	delete(r.sessions, token)
	r.sessionMutex.Unlock()
}

// === Chat History Operations ===

// SaveChatMessage 保存聊天消息
func (r *SQLiteRepository) SaveChatMessage(role, content string) error {
	_, err := r.db.Exec(
		"INSERT INTO chat_messages (role, content, created_at) VALUES (?, ?, ?)",
		role, content, time.Now(),
	)
	return err
}

// GetChatHistory 获取聊天历史：取最近的 limit 条，按时间正序返回
func (r *SQLiteRepository) GetChatHistory(limit int) ([]ChatHistoryRecord, error) {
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
func (r *SQLiteRepository) CleanupOldMessages(olderThan time.Duration) (int64, error) {
	cutoff := time.Now().Add(-olderThan)
	result, err := r.db.Exec("DELETE FROM chat_messages WHERE created_at < ?", cutoff)
	if err != nil {
		return 0, err
	}
	return result.RowsAffected()
}

// ClearChatHistory 清空聊天历史
func (r *SQLiteRepository) ClearChatHistory() error {
	_, err := r.db.Exec("DELETE FROM chat_messages")
	return err
}

// DB 返回底层数据库连接（用于初始化聊天历史表等）
func (r *SQLiteRepository) DB() *sql.DB {
	return r.db
}

// Close 关闭底层数据库连接。生产进程随生命周期常驻无需调用，
// 主要供测试释放文件句柄（Windows 上句柄未关时临时目录无法清理）。
func (r *SQLiteRepository) Close() error {
	return r.db.Close()
}
