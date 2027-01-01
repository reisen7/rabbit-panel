package sqlite

import (
	"database/sql"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"time"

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
	GetTokenVersion(username string) (int64, error)
	IncrementTokenVersion(username string) (int64, error)
	UpdatePassword(username, newPasswordHash string) error
	VerifyPassword(userID int, password string) error
	ChangePassword(username, oldPassword, newPassword string) error
	UserExists() (bool, error)
	SaveTOTPConfig(userID int, secretEnc string, hashes []string, step int64) error
	DisableTOTP(userID int) error
	ConsumeTOTPStep(userID int, step int64) (bool, error)
	ReplaceRecoveryCodeHashes(userID int, hashes []string) error
	ConsumeRecoveryCode(userID int, normalizedCode string) (bool, int, error)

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

// Store SQLite 数据库实现
type Store struct {
	db            *sql.DB
	dataDir       string
	sessions      map[string]*SessionRecord
	sessionMutex  sync.RWMutex
	recoveryMutex sync.Mutex
}

// New 创建 SQLite 仓库实例
func New(dbPath string) (*Store, error) {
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

	repo := &Store{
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
func (r *Store) initTables() error {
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

	if err := r.migrateUserAuth(); err != nil {
		return fmt.Errorf("迁移用户认证字段失败: %w", err)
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

	if err := r.initAuditLogs(); err != nil {
		return err
	}

	if err := r.initSystemMetrics(); err != nil {
		return err
	}

	return r.initSchedules()
}

// DB 返回底层数据库连接（用于初始化聊天历史表等）
func (r *Store) DB() *sql.DB {
	return r.db
}

// Close 关闭底层数据库连接。生产进程随生命周期常驻无需调用，
// 主要供测试释放文件句柄（Windows 上句柄未关时临时目录无法清理）。
func (r *Store) Close() error {
	return r.db.Close()
}

func (r *Store) migrateUserAuth() error {
	rows, err := r.db.Query("PRAGMA table_info(users)")
	if err != nil {
		return err
	}
	defer rows.Close()
	existing := make(map[string]bool)
	for rows.Next() {
		var name string
		var discard any
		if err := rows.Scan(&discard, &name, &discard, &discard, &discard, &discard); err != nil {
			return err
		}
		existing[name] = true
	}
	if err := rows.Err(); err != nil {
		return err
	}
	// Release the only connection before issuing ALTER TABLE.
	if err := rows.Close(); err != nil {
		return err
	}
	for _, column := range []struct{ name, definition string }{
		{"token_version", "INTEGER NOT NULL DEFAULT 1"},
		{"totp_enabled", "INTEGER NOT NULL DEFAULT 0"},
		{"totp_secret_enc", "TEXT NOT NULL DEFAULT ''"},
		{"totp_recovery_hashes", "TEXT NOT NULL DEFAULT ''"},
		{"totp_last_step", "INTEGER NOT NULL DEFAULT 0"},
	} {
		if !existing[column.name] {
			if _, err := r.db.Exec("ALTER TABLE users ADD COLUMN " + column.name + " " + column.definition); err != nil {
				return fmt.Errorf("%s: %w", column.name, err)
			}
		}
	}
	return nil
}
