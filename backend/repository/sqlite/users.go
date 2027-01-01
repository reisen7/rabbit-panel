package sqlite

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"strings"
	"time"

	"golang.org/x/crypto/bcrypt"
)

// UserRecord 用户记录
type UserRecord struct {
	ID                 int
	Username           string
	PasswordHash       string `json:"-"`
	TokenVersion       int64  `json:"-"`
	TOTPEnabled        bool
	TOTPSecretEnc      string   `json:"-"`
	TOTPRecoveryHashes []string `json:"-"`
	TOTPLastStep       int64    `json:"-"`
	NeedChangePassword bool
	CreatedAt          time.Time
	UpdatedAt          time.Time
}

// CreateUser 创建用户
func (r *Store) CreateUser(username, password string) error {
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
func (r *Store) CreateUserWithFlags(username, passwordHash string, needChangePassword bool) error {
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

const selectUser = `SELECT id, username, password_hash, need_change_password, created_at, updated_at,
	totp_enabled, totp_secret_enc, totp_recovery_hashes, totp_last_step, token_version FROM users`

func scanUser(row interface{ Scan(...any) error }) (*UserRecord, error) {
	var user UserRecord
	var hashes string
	err := row.Scan(&user.ID, &user.Username, &user.PasswordHash, &user.NeedChangePassword,
		&user.CreatedAt, &user.UpdatedAt, &user.TOTPEnabled, &user.TOTPSecretEnc, &hashes, &user.TOTPLastStep, &user.TokenVersion)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	user.TokenVersion = max(user.TokenVersion, 1)
	if hashes != "" {
		if err := json.Unmarshal([]byte(hashes), &user.TOTPRecoveryHashes); err != nil {
			return nil, fmt.Errorf("读取恢复码哈希失败: %w", err)
		}
	}
	return &user, nil
}

func (r *Store) GetUser(username string) (*UserRecord, error) {
	return scanUser(r.db.QueryRow(selectUser+" WHERE username = ?", username))
}

func (r *Store) GetTokenVersion(username string) (int64, error) {
	var version int64
	if err := r.db.QueryRow("SELECT token_version FROM users WHERE username = ?", username).Scan(&version); err != nil {
		return 0, err
	}
	return max(version, 1), nil
}

// Rotate in the same statement as each credential change, including TOTP,
// so a failed write cannot leave a new credential with the previous sessions.
const rotateTokenVersion = `token_version = CASE WHEN token_version < 1 THEN 2 ELSE token_version + 1 END,
	updated_at = CURRENT_TIMESTAMP`

func (r *Store) IncrementTokenVersion(username string) (int64, error) {
	var version int64
	err := r.db.QueryRow("UPDATE users SET "+rotateTokenVersion+" WHERE username = ? RETURNING token_version", username).Scan(&version)
	return version, err
}

// UpdatePassword 更新密码
func (r *Store) UpdatePassword(username, newPasswordHash string) error {
	_, err := r.db.Exec(
		"UPDATE users SET password_hash = ?, need_change_password = 0, "+rotateTokenVersion+" WHERE username = ?",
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

// initialAdminPasswordKey 与 config/bootstrap 包引导逻辑约定写入 secrets.env 的键名。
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
func (r *Store) UserExists() (bool, error) {
	var count int
	err := r.db.QueryRow("SELECT COUNT(*) FROM users").Scan(&count)
	return count > 0, err
}

// VerifyPassword 验证用户密码
func (r *Store) VerifyPassword(userID int, password string) error {
	var hash string
	err := r.db.QueryRow("SELECT password_hash FROM users WHERE id = ?", userID).Scan(&hash)
	if err != nil {
		return fmt.Errorf("用户不存在")
	}
	return bcrypt.CompareHashAndPassword([]byte(hash), []byte(password))
}

// ChangePassword 修改用户密码
func (r *Store) ChangePassword(username, oldPassword, newPassword string) error {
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

func (r *Store) GetUserByID(id int) (*UserRecord, error) {
	return scanUser(r.db.QueryRow(selectUser+" WHERE id = ?", id))
}

func (r *Store) GetAllUsers() ([]*UserRecord, error) {
	rows, err := r.db.Query(selectUser)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var users []*UserRecord
	for rows.Next() {
		user, err := scanUser(rows)
		if err != nil {
			return nil, err
		}
		users = append(users, user)
	}
	return users, rows.Err()
}

func (r *Store) SaveTOTPConfig(userID int, secretEnc string, hashes []string, step int64) error {
	raw, err := json.Marshal(hashes)
	if err != nil {
		return err
	}
	return requireTOTPUpdate(r.db.Exec(`UPDATE users SET totp_enabled = 1, totp_secret_enc = ?,
		totp_recovery_hashes = ?, totp_last_step = ?, `+rotateTokenVersion+` WHERE id = ? AND totp_enabled = 0`,
		secretEnc, string(raw), step, userID))
}

func (r *Store) DisableTOTP(userID int) error {
	return requireTOTPUpdate(r.db.Exec(`UPDATE users SET totp_enabled = 0, totp_secret_enc = '',
		totp_recovery_hashes = '', totp_last_step = 0, `+rotateTokenVersion+` WHERE id = ? AND totp_enabled = 1`, userID))
}

func (r *Store) ReplaceRecoveryCodeHashes(userID int, hashes []string) error {
	raw, err := json.Marshal(hashes)
	if err != nil {
		return err
	}
	return requireTOTPUpdate(r.db.Exec(`UPDATE users SET totp_recovery_hashes = ?
		WHERE id = ? AND totp_enabled = 1`, string(raw), userID))
}

func requireTOTPUpdate(result sql.Result, err error) error {
	if err != nil {
		return err
	}
	n, err := result.RowsAffected()
	if err == nil && n != 1 {
		return sql.ErrNoRows
	}
	return err
}

func (r *Store) ConsumeTOTPStep(userID int, step int64) (bool, error) {
	result, err := r.db.Exec(`UPDATE users SET totp_last_step = ?
		WHERE id = ? AND totp_enabled = 1 AND totp_last_step < ?`, step, userID, step)
	if err != nil {
		return false, err
	}
	n, err := result.RowsAffected()
	return n == 1, err
}

func (r *Store) ConsumeRecoveryCode(userID int, normalizedCode string) (bool, int, error) {
	// Don't hold the only SQLite connection during bcrypt. CAS also protects
	// against concurrent regeneration, disable, and writers in another process.
	r.recoveryMutex.Lock()
	defer r.recoveryMutex.Unlock()
	var raw string
	err := r.db.QueryRow("SELECT totp_recovery_hashes FROM users WHERE id = ? AND totp_enabled = 1", userID).Scan(&raw)
	if err == sql.ErrNoRows {
		return false, 0, nil
	}
	if err != nil {
		return false, 0, err
	}
	var hashes []string
	if err := json.Unmarshal([]byte(raw), &hashes); err != nil {
		return false, 0, err
	}
	for i, hash := range hashes {
		if err := bcrypt.CompareHashAndPassword([]byte(hash), []byte(normalizedCode)); err != nil {
			if err != bcrypt.ErrMismatchedHashAndPassword {
				return false, 0, err
			}
			continue
		}
		hashes = append(hashes[:i], hashes[i+1:]...)
		next, err := json.Marshal(hashes)
		if err != nil {
			return false, 0, err
		}
		result, err := r.db.Exec(`UPDATE users SET totp_recovery_hashes = ?
			WHERE id = ? AND totp_enabled = 1 AND totp_recovery_hashes = ?`, string(next), userID, raw)
		if err != nil {
			return false, 0, err
		}
		n, err := result.RowsAffected()
		return n == 1, len(hashes), err
	}
	return false, len(hashes), nil
}
