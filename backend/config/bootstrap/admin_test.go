package bootstrap

import (
	"bytes"
	"log"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"golang.org/x/crypto/bcrypt"

	"rabbit-panel/repository/sqlite"
)

func newTestRepo(t *testing.T, dir string) *sqlite.Store {
	t.Helper()
	repo, err := sqlite.New(filepath.Join(dir, "auth.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { repo.Close() })
	return repo
}

// captureLog 重定向标准日志输出，返回恢复函数。
func captureLog(t *testing.T) (*bytes.Buffer, func()) {
	t.Helper()
	var buf bytes.Buffer
	original := log.Writer()
	log.SetOutput(&buf)
	return &buf, func() { log.SetOutput(original) }
}

// 首次启动：users 表为空时创建 admin，bcrypt 可验证生成密码，
// need_change_password 置 1，密码写入 secrets.env 且日志 banner 可见。
func TestEnsureInitialAdminFirstBoot(t *testing.T) {
	dir := t.TempDir()
	repo := newTestRepo(t, dir)

	buf, restore := captureLog(t)
	if err := EnsureInitialAdmin(repo, dir); err != nil {
		t.Fatal(err)
	}
	restore()

	user, err := repo.GetUser("admin")
	if err != nil || user == nil {
		t.Fatalf("admin user not created: %v", err)
	}
	if !user.NeedChangePassword {
		t.Fatal("initial admin must require password change")
	}

	// secrets.env 里的密码必须能通过 bcrypt 校验，且与日志打印的一致
	persisted := readPersistedSecret(dir, initialAdminPasswordKey)
	if persisted == "" {
		t.Fatal("initial password not persisted to secrets.env")
	}
	if len(persisted) != initialPasswordLen {
		t.Fatalf("expected %d-char password, got %d", initialPasswordLen, len(persisted))
	}
	if err := bcrypt.CompareHashAndPassword([]byte(user.PasswordHash), []byte(persisted)); err != nil {
		t.Fatal("persisted password does not match stored hash")
	}

	out := buf.String()
	if !strings.Contains(out, "初始密码（仅首次启动生成）") {
		t.Fatal("startup log must identify the initial password banner")
	}
	if !strings.Contains(out, persisted) {
		t.Fatal("initial password must be printed in the startup log banner")
	}
	if !strings.Contains(out, "secrets.env") {
		t.Fatal("banner must mention the backup location")
	}

	// 文件权限收紧到 0600。Windows 权限模型不支持 Unix chmod 语义，
	// 0600 写入后读回映射为 0666，该断言仅在类 Unix 上有意义。
	if runtime.GOOS != "windows" {
		info, err := os.Stat(filepath.Join(dir, secretsFileName))
		if err != nil {
			t.Fatal(err)
		}
		if perm := info.Mode().Perm(); perm != 0600 {
			t.Fatalf("secrets.env permission = %o, want 600", perm)
		}
	}
}

// 幂等：users 表非空时不再生成、不再打 banner、不覆盖现有账户。
func TestEnsureInitialAdminIdempotent(t *testing.T) {
	dir := t.TempDir()
	repo := newTestRepo(t, dir)

	buf, restore := captureLog(t)
	if err := EnsureInitialAdmin(repo, dir); err != nil {
		t.Fatal(err)
	}
	restore()
	first := readPersistedSecret(dir, initialAdminPasswordKey)

	// 二次调用（模拟重启）：banner 不得再出现，文件内容不变
	buf, restore = captureLog(t)
	if err := EnsureInitialAdmin(repo, dir); err != nil {
		t.Fatal(err)
	}
	restore()

	if buf.Len() != 0 {
		t.Fatalf("second boot must stay silent, got %q", buf.String())
	}
	if got := readPersistedSecret(dir, initialAdminPasswordKey); got != first {
		t.Fatal("persisted initial password must be stable across restarts")
	}
}

// ADMIN_PASSWORD 环境变量优先于随机生成，且不落盘、不打印密码本身。
func TestEnsureInitialAdminUsesEnvPassword(t *testing.T) {
	dir := t.TempDir()
	repo := newTestRepo(t, dir)
	t.Setenv("ADMIN_PASSWORD", "my-s3cret-pass")

	buf, restore := captureLog(t)
	if err := EnsureInitialAdmin(repo, dir); err != nil {
		t.Fatal(err)
	}
	restore()

	user, err := repo.GetUser("admin")
	if err != nil || user == nil {
		t.Fatalf("admin user not created: %v", err)
	}
	if err := bcrypt.CompareHashAndPassword([]byte(user.PasswordHash), []byte("my-s3cret-pass")); err != nil {
		t.Fatal("stored hash does not match ADMIN_PASSWORD")
	}
	// 用户自己提供的密码无需备份：写进 secrets.env 反而徒增明文暴露面
	if got := readPersistedSecret(dir, initialAdminPasswordKey); got != "" {
		t.Fatal("env-provided password must not be persisted")
	}
	out := buf.String()
	if strings.Contains(out, "my-s3cret-pass") {
		t.Fatal("env-provided password value must not be logged")
	}
	if strings.Contains(out, "管理员") || strings.Contains(out, "admin") {
		t.Fatal("startup log should not prompt for an account name")
	}
	if !strings.Contains(out, "ADMIN_PASSWORD") {
		t.Fatal("log must acknowledge ADMIN_PASSWORD usage")
	}
}

// 短于强度下限的 ADMIN_PASSWORD 直接拒绝启动，避免引导出弱凭证。
func TestEnsureInitialAdminRejectsShortEnvPassword(t *testing.T) {
	dir := t.TempDir()
	repo := newTestRepo(t, dir)
	t.Setenv("ADMIN_PASSWORD", "short")

	if err := EnsureInitialAdmin(repo, dir); err == nil {
		t.Fatal("expected error for short ADMIN_PASSWORD")
	}
	// 拒绝后不得留下半成品账户
	if exists, _ := repo.UserExists(); exists {
		t.Fatal("no user must be created when ADMIN_PASSWORD is rejected")
	}
}

// 生成的密码只含无歧义字符集，且两次生成不相同（随机性冒烟测试）。
func TestGenerateInitialPassword(t *testing.T) {
	first, err := generateInitialPassword()
	if err != nil {
		t.Fatal(err)
	}
	if len(first) != initialPasswordLen {
		t.Fatalf("len = %d, want %d", len(first), initialPasswordLen)
	}
	for _, r := range first {
		if !strings.ContainsRune(initialPasswordAlphabet, r) {
			t.Fatalf("unexpected char %q in password", r)
		}
	}
	second, err := generateInitialPassword()
	if err != nil {
		t.Fatal(err)
	}
	if first == second {
		t.Fatal("two generated passwords must differ")
	}
}
