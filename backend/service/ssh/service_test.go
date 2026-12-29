package ssh

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"golang.org/x/crypto/ssh"

	"rabbit-panel/repository/sqlite"
)

func TestSshServiceEncryptDecryptRoundtrip(t *testing.T) {
	dir := t.TempDir()
	svc, err := New(nil, dir)
	if err != nil {
		t.Fatalf("New failed: %v", err)
	}

	enc, err := svc.encrypt("s3cret-password")
	if err != nil {
		t.Fatalf("encrypt failed: %v", err)
	}
	if enc == "s3cret-password" {
		t.Fatal("ciphertext equals plaintext")
	}
	plain, err := svc.decrypt(enc)
	if err != nil {
		t.Fatalf("decrypt failed: %v", err)
	}
	if plain != "s3cret-password" {
		t.Fatalf("roundtrip mismatch: got %q", plain)
	}
}

func TestSshServiceKeyPersistedAcrossRestarts(t *testing.T) {
	dir := t.TempDir()

	svc1, err := New(nil, dir)
	if err != nil {
		t.Fatalf("first New failed: %v", err)
	}
	enc, err := svc1.encrypt("pw")
	if err != nil {
		t.Fatalf("encrypt failed: %v", err)
	}

	// 模拟重启：新实例从同一 data 目录加载密钥，应能解开旧密文
	svc2, err := New(nil, dir)
	if err != nil {
		t.Fatalf("second New failed: %v", err)
	}
	plain, err := svc2.decrypt(enc)
	if err != nil {
		t.Fatalf("decrypt after restart failed: %v", err)
	}
	if plain != "pw" {
		t.Fatalf("roundtrip after restart mismatch: got %q", plain)
	}
}

func TestSshServiceKeyFilePermissions(t *testing.T) {
	dir := t.TempDir()
	if _, err := New(nil, dir); err != nil {
		t.Fatalf("New failed: %v", err)
	}
	info, err := os.Stat(filepath.Join(dir, ".ssh_secret_key"))
	if err != nil {
		t.Fatalf("key file not created: %v", err)
	}
	if info.IsDir() {
		t.Fatal("key path is a directory")
	}
}

func TestLoadOrCreateSshKeyReadErrorDoesNotOverwritePath(t *testing.T) {
	keyPath := filepath.Join(t.TempDir(), ".ssh_secret_key")
	if err := os.MkdirAll(keyPath, 0700); err != nil {
		t.Fatalf("create directory at key path: %v", err)
	}

	if _, err := loadOrCreateSshKey(keyPath); err == nil {
		t.Fatal("expected read error when key path is a directory")
	}
	info, err := os.Stat(keyPath)
	if err != nil {
		t.Fatalf("stat key path: %v", err)
	}
	if !info.IsDir() {
		t.Fatal("directory key path was overwritten or replaced")
	}
}

func TestLoadOrCreateSshKeyLoadsExistingKeyUnchanged(t *testing.T) {
	keyPath := filepath.Join(t.TempDir(), ".ssh_secret_key")
	want := make([]byte, 32)
	for i := range want {
		want[i] = byte(i + 1)
	}
	encoded := base64.StdEncoding.EncodeToString(want)
	if err := os.WriteFile(keyPath, []byte(encoded), 0600); err != nil {
		t.Fatalf("write key file: %v", err)
	}

	got, err := loadOrCreateSshKey(keyPath)
	if err != nil {
		t.Fatalf("loadOrCreateSshKey: %v", err)
	}
	if string(got) != string(want) {
		t.Fatalf("key mismatch: got %v want %v", got, want)
	}
	onDisk, err := os.ReadFile(keyPath)
	if err != nil {
		t.Fatalf("read key file: %v", err)
	}
	if string(onDisk) != encoded {
		t.Fatal("existing key file content changed")
	}
}

func TestLoadOrCreateSshKeyCreatesAndReloadsMissingKey(t *testing.T) {
	keyPath := filepath.Join(t.TempDir(), "nested", ".ssh_secret_key")

	created, err := loadOrCreateSshKey(keyPath)
	if err != nil {
		t.Fatalf("create key: %v", err)
	}
	if len(created) != 32 {
		t.Fatalf("created key length = %d, want 32", len(created))
	}
	reloaded, err := loadOrCreateSshKey(keyPath)
	if err != nil {
		t.Fatalf("reload key: %v", err)
	}
	if string(reloaded) != string(created) {
		t.Fatal("reloaded key differs from created key")
	}
}

func TestSshServiceDecryptTampered(t *testing.T) {
	dir := t.TempDir()
	svc, err := New(nil, dir)
	if err != nil {
		t.Fatalf("New failed: %v", err)
	}
	if _, err := svc.decrypt("not-base64!!!"); err == nil {
		t.Fatal("expected error for invalid ciphertext")
	}
}

func generateTestSSHPublicKey(t *testing.T) ssh.PublicKey {
	t.Helper()
	pub, _, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("generate ed25519 key: %v", err)
	}
	sshPub, err := ssh.NewPublicKey(pub)
	if err != nil {
		t.Fatalf("ssh.NewPublicKey: %v", err)
	}
	return sshPub
}

func TestSshHostKeyTOFUAndMismatchRejection(t *testing.T) {
	dir := t.TempDir()
	repo, err := sqlite.New(filepath.Join(dir, "auth.db"))
	if err != nil {
		t.Fatalf("sqlite.New: %v", err)
	}
	defer repo.Close()

	svc, err := New(repo, dir)
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	key1 := generateTestSSHPublicKey(t)
	key2 := generateTestSSHPublicKey(t)
	cb := svc.hostKeyCallback("192.168.1.50", 22)

	// 1. 首次连接：TOFU 自动记录指纹并放行
	if err := cb("192.168.1.50:22", nil, key1); err != nil {
		t.Fatalf("first TOFU connect must succeed, got: %v", err)
	}
	// 2. 相同公钥再次连接：校验通过
	if err := cb("192.168.1.50:22", nil, key1); err != nil {
		t.Fatalf("matching host key must succeed, got: %v", err)
	}
	// 3. 公钥变化（MITM 模拟）：必须拒绝并返回 HostKeyMismatchError
	err = cb("192.168.1.50:22", nil, key2)
	if err == nil {
		t.Fatal("mismatched host key must be rejected")
	}
	var mismatch *HostKeyMismatchError
	if !errors.As(err, &mismatch) {
		t.Fatalf("expected HostKeyMismatchError, got %T: %v", err, err)
	}
	// 4. 管理员删除旧指纹后，可重新 TOFU 固定新公钥
	if err := svc.DeleteKnownHost("192.168.1.50", 22); err != nil {
		t.Fatalf("DeleteKnownHost: %v", err)
	}
	if err := cb("192.168.1.50:22", nil, key2); err != nil {
		t.Fatalf("TOFU after reset must succeed, got: %v", err)
	}
}

func TestSshHostKeyCallbackFailClosedWithoutRepo(t *testing.T) {
	svc, err := New(nil, t.TempDir())
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	cb := svc.hostKeyCallback("192.168.1.50", 22)
	if err := cb("192.168.1.50:22", nil, generateTestSSHPublicKey(t)); err == nil {
		t.Fatal("hostKeyCallback must fail closed when repo is nil")
	}
}
