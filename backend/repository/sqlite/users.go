package sqlite

import (
	"database/sql"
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
	PasswordHash       string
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

// GetUser 获取用户
func (r *Store) GetUser(username string) (*UserRecord, error) {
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
func (r *Store) UpdatePassword(username, newPasswordHash string) error {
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

// GetUserByID 根据ID获取用户
func (r *Store) GetUserByID(id int) (*UserRecord, error) {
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
func (r *Store) GetAllUsers() ([]*UserRecord, error) {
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
