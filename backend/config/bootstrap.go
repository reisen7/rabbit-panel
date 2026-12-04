package config

import (
	"crypto/rand"
	"fmt"
	"log"
	"os"
	"strings"

	"golang.org/x/crypto/bcrypt"

	"rabbit-panel/repository"
)

// 初始管理员用户名固定为 admin，密码不再固定。
const initialAdminUsername = "admin"

// initialAdminPasswordKey 是随机初始密码在 dataDir/secrets.env 中的键名；
// 首次修改密码后由 repository 层将该行从文件中移除。
const initialAdminPasswordKey = "INITIAL_ADMIN_PASSWORD"

// initialPasswordLen 与 initialPasswordAlphabet 共同决定初始密码强度：
// 字符集去掉易混淆的 0/O/o、1/l/I 后剩 53 个字符，16 位约 90 bits 熵。
// 它只是一次性引导凭证（首次登录即强制修改），无需更强的字符集换来难敲的符号。
const (
	initialPasswordLen      = 16
	initialPasswordAlphabet = "abcdefghjkmnpqrstuvwxyzABCDEFGHJKLMNPQRSTUVWXYZ23456789"
)

// EnsureInitialAdmin 首次启动引导：users 表为空时创建初始管理员账户。
//
// 密码来源优先级：ADMIN_PASSWORD 环境变量 > 随机生成。
// 随机生成的密码打印到启动日志并备份到 dataDir/secrets.env（0600），
// 防止用户错过日志后被锁在门外；首次修改密码后由 repository 层从文件中移除。
// 已存在任何用户（升级、重启）时完全跳过，行为与旧版本一致。
func EnsureInitialAdmin(repo *repository.SQLiteRepository, dataDir string) error {
	exists, err := repo.UserExists()
	if err != nil {
		return fmt.Errorf("查询用户失败: %w", err)
	}
	if exists {
		return nil
	}

	if envPassword := trimEnv("ADMIN_PASSWORD"); envPassword != "" {
		if len(envPassword) < 8 {
			return fmt.Errorf("ADMIN_PASSWORD 长度至少 8 位（与面板密码强度要求一致）")
		}
		if err := createInitialAdmin(repo, envPassword); err != nil {
			return err
		}
		log.Printf("首次启动：已使用 ADMIN_PASSWORD 环境变量创建初始管理员账户 %s，首次登录后需修改密码", initialAdminUsername)
		return nil
	}

	password, err := generateInitialPassword()
	if err != nil {
		return fmt.Errorf("生成初始密码失败: %w", err)
	}
	if err := createInitialAdmin(repo, password); err != nil {
		return err
	}

	persisted := true
	if err := persistSecret(dataDir, initialAdminPasswordKey, password); err != nil {
		persisted = false
		log.Printf("警告: 初始密码无法备份到 %s（%v），请立即从上方日志记录密码", dataDir, err)
	}
	logInitialPasswordBanner(password, persisted)
	return nil
}

// createInitialAdmin 写入初始管理员，need_change_password 置 1 触发强制改密链路。
func createInitialAdmin(repo *repository.SQLiteRepository, password string) error {
	hash, err := bcrypt.GenerateFromPassword([]byte(password), bcrypt.DefaultCost)
	if err != nil {
		return fmt.Errorf("生成密码哈希失败: %w", err)
	}
	if err := repo.CreateUserWithFlags(initialAdminUsername, string(hash), true); err != nil {
		return fmt.Errorf("创建初始管理员失败: %w", err)
	}
	return nil
}

// generateInitialPassword 用拒绝采样生成均匀分布的随机密码（避免取模偏差）。
func generateInitialPassword() (string, error) {
	const alphabetLen = byte(len(initialPasswordAlphabet))
	// 256 以内最大的 alphabetLen 倍数，落在 [0, limit) 的字节直接取模无偏差
	limit := 256 - (256 % int(alphabetLen))

	out := make([]byte, 0, initialPasswordLen)
	buf := make([]byte, initialPasswordLen*2) // 冗余采样，减少循环次数
	for len(out) < initialPasswordLen {
		if _, err := rand.Read(buf); err != nil {
			return "", err
		}
		for _, b := range buf {
			if int(b) >= limit {
				continue
			}
			out = append(out, initialPasswordAlphabet[b%alphabetLen])
			if len(out) == initialPasswordLen {
				break
			}
		}
	}
	return string(out), nil
}

// logInitialPasswordBanner 把初始密码醒目地打进启动日志。
// 与 JWT/NODE 密钥不同：初始密码是一次性引导凭证，首次登录修改后即失效，
// 泄漏窗口极小，而用户拿不到它的代价是被锁死，因此直接打印。
// 排版不用框线对齐（中英文混排宽度难算），靠分隔行 + 缩进保证醒目。
func logInitialPasswordBanner(password string, persisted bool) {
	backup := "备份失败，仅此一处可见，请立即记录"
	if persisted {
		backup = "已备份到 ./data/secrets.env，改密后自动移除"
	}
	log.Printf("\n"+
		"┌────────────────────────────────────────────────────────────\n"+
		"│ 初始管理员密码（仅首次启动生成）\n"+
		"│   用户名: %s\n"+
		"│   密  码: %s\n"+
		"│   首次登录后将强制修改密码（%s）\n"+
		"└────────────────────────────────────────────────────────────",
		initialAdminUsername, password, backup)
}

// trimEnv 读取并裁剪环境变量；空串视为未设置。
func trimEnv(key string) string {
	value := os.Getenv(key)
	if value == "" {
		return ""
	}
	trimmed := strings.TrimSpace(value)
	return trimmed
}
