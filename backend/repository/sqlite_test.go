package repository

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func newTestRepo(t *testing.T, dir string) *SQLiteRepository {
	t.Helper()
	repo, err := NewSQLiteRepository(filepath.Join(dir, "auth.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { repo.Close() })
	return repo
}

func writeSecrets(t *testing.T, dir, content string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, "secrets.env"), []byte(content), 0600); err != nil {
		t.Fatal(err)
	}
}

func readSecrets(t *testing.T, dir string) string {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(dir, "secrets.env"))
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

// 删除初始密码行时必须保留其他密钥行。
func TestRemoveInitialPasswordBackupKeepsOtherKeys(t *testing.T) {
	dir := t.TempDir()
	writeSecrets(t, dir, "JWT_SECRET=aaa\nNODE_SECRET=bbb\nINITIAL_ADMIN_PASSWORD=ccc\n")

	if err := removeInitialPasswordBackup(dir); err != nil {
		t.Fatal(err)
	}

	content := readSecrets(t, dir)
	if strings.Contains(content, "INITIAL_ADMIN_PASSWORD") {
		t.Fatalf("initial password line not removed: %q", content)
	}
	if !strings.Contains(content, "JWT_SECRET=aaa") || !strings.Contains(content, "NODE_SECRET=bbb") {
		t.Fatalf("other keys must be preserved, got %q", content)
	}

	// 文件权限仍收紧在 0600（Windows 权限模型无 Unix chmod 语义，跳过该断言）
	if runtime.GOOS != "windows" {
		info, err := os.Stat(filepath.Join(dir, "secrets.env"))
		if err != nil {
			t.Fatal(err)
		}
		if perm := info.Mode().Perm(); perm != 0600 {
			t.Fatalf("secrets.env permission = %o, want 600", perm)
		}
	}
}

// 文件不存在或没有目标键时视为无需清理，不报错。
func TestRemoveInitialPasswordBackupNoop(t *testing.T) {
	dir := t.TempDir()
	if err := removeInitialPasswordBackup(dir); err != nil {
		t.Fatalf("missing file must be a noop: %v", err)
	}

	writeSecrets(t, dir, "JWT_SECRET=aaa\n")
	if err := removeInitialPasswordBackup(dir); err != nil {
		t.Fatalf("missing key must be a noop: %v", err)
	}
	if got := readSecrets(t, dir); got != "JWT_SECRET=aaa\n" {
		t.Fatalf("file must stay untouched, got %q", got)
	}
}

// 改密成功（need_change_password 归零）后初始密码备份被清除——一次性凭证不留痕。
func TestUpdatePasswordClearsInitialPasswordBackup(t *testing.T) {
	dir := t.TempDir()
	repo := newTestRepo(t, dir)

	if err := repo.CreateUserWithFlags("admin", "$2a$10$abcdefghijklmnopqrstuv", true); err != nil {
		t.Fatal(err)
	}
	writeSecrets(t, dir, "JWT_SECRET=aaa\nINITIAL_ADMIN_PASSWORD=ccc\n")

	if err := repo.UpdatePassword("admin", "$2a$10$abcdefghijklmnopqrstuv"); err != nil {
		t.Fatal(err)
	}

	content := readSecrets(t, dir)
	if strings.Contains(content, "INITIAL_ADMIN_PASSWORD") {
		t.Fatalf("backup must be cleared after password change: %q", content)
	}
	if !strings.Contains(content, "JWT_SECRET=aaa") {
		t.Fatalf("other keys must survive, got %q", content)
	}

	user, err := repo.GetUser("admin")
	if err != nil || user == nil {
		t.Fatal(err)
	}
	if user.NeedChangePassword {
		t.Fatal("need_change_password must be cleared after update")
	}
}

// 没有备份文件时改密不受任何影响。
func TestUpdatePasswordWithoutBackupFile(t *testing.T) {
	dir := t.TempDir()
	repo := newTestRepo(t, dir)

	if err := repo.CreateUserWithFlags("admin", "$2a$10$abcdefghijklmnopqrstuv", true); err != nil {
		t.Fatal(err)
	}
	if err := repo.UpdatePassword("admin", "$2a$10$abcdefghijklmnopqrstuv"); err != nil {
		t.Fatal(err)
	}
}

func TestSQLiteWALAndConcurrentWrites(t *testing.T) {
	dir := t.TempDir()
	repo := newTestRepo(t, dir)

	var journalMode string
	if err := repo.DB().QueryRow("PRAGMA journal_mode;").Scan(&journalMode); err != nil {
		t.Fatal(err)
	}
	if !strings.EqualFold(journalMode, "wal") {
		t.Fatalf("expected WAL journal_mode, got %q", journalMode)
	}

	var busyTimeout int
	if err := repo.DB().QueryRow("PRAGMA busy_timeout;").Scan(&busyTimeout); err != nil {
		t.Fatal(err)
	}
	if busyTimeout < 5000 {
		t.Fatalf("expected busy_timeout >= 5000, got %d", busyTimeout)
	}

	if stats := repo.DB().Stats(); stats.MaxOpenConnections != 1 {
		t.Fatalf("expected MaxOpenConnections=1, got %d", stats.MaxOpenConnections)
	}

	// 并发写入与读取压测：在单写连接 + WAL + busy_timeout 下不应出现 SQLITE_BUSY
	errCh := make(chan error, 40)
	for g := 0; g < 8; g++ {
		go func() {
			for i := 0; i < 5; i++ {
				if err := repo.SaveChatMessage("user", "concurrent message"); err != nil {
					errCh <- err
					return
				}
				if _, err := repo.GetChatHistory(10); err != nil {
					errCh <- err
					return
				}
			}
			errCh <- nil
		}()
	}
	for g := 0; g < 8; g++ {
		if err := <-errCh; err != nil {
			t.Fatalf("concurrent sqlite operation failed: %v", err)
		}
	}
}
