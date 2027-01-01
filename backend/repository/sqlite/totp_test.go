package sqlite

import (
	"database/sql"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"

	"golang.org/x/crypto/bcrypt"
)

func TestTOTPMigrationPreservesLegacyUsersAndEnabledConfig(t *testing.T) {
	dir := t.TempDir()
	db, err := sql.Open("sqlite", filepath.Join(dir, "auth.db"))
	if err != nil {
		t.Fatal(err)
	}
	_, err = db.Exec(`CREATE TABLE users (id INTEGER PRIMARY KEY, username TEXT, password_hash TEXT,
		need_change_password INTEGER, created_at DATETIME, updated_at DATETIME);
		INSERT INTO users VALUES(7, 'admin', 'existing', 1, CURRENT_TIMESTAMP, CURRENT_TIMESTAMP)`)
	if err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	repo := newTestRepo(t, dir)
	u, err := repo.GetUser("admin")
	if err != nil || u == nil || u.ID != 7 || u.PasswordHash != "existing" || !u.NeedChangePassword ||
		u.TOTPEnabled || u.TOTPSecretEnc != "" || u.TOTPLastStep != 0 || len(u.TOTPRecoveryHashes) != 0 {
		t.Fatalf("legacy row or defaults changed: %v", err)
	}
	if err := repo.SaveTOTPConfig(7, "encrypted", []string{"hash"}, 42); err != nil {
		t.Fatal(err)
	}
	if err := repo.Close(); err != nil {
		t.Fatal(err)
	}
	repo = newTestRepo(t, dir)
	u, err = repo.GetUserByID(7)
	if err != nil || u == nil || !u.TOTPEnabled || u.TOTPSecretEnc != "encrypted" ||
		u.TOTPLastStep != 42 || len(u.TOTPRecoveryHashes) != 1 || u.TOTPRecoveryHashes[0] != "hash" {
		t.Fatalf("migration reset enabled config: %v", err)
	}
}

func TestConcurrentTOTPAndRecoveryConsumptionAcceptExactlyOnce(t *testing.T) {
	repo := newTestRepo(t, t.TempDir())
	if err := repo.CreateUserWithFlags("admin", "existing", false); err != nil {
		t.Fatal(err)
	}
	const code = "ABCD2345"
	hash, err := bcrypt.GenerateFromPassword([]byte(code), bcrypt.MinCost)
	if err != nil {
		t.Fatal(err)
	}
	if err := repo.SaveTOTPConfig(1, "encrypted", []string{string(hash)}, 42); err != nil {
		t.Fatal(err)
	}
	if err := repo.SaveTOTPConfig(1, "replacement", nil, 0); err == nil {
		t.Fatal("overwrote an enabled config")
	}
	for _, step := range []int64{41, 42} {
		if ok, err := repo.ConsumeTOTPStep(1, step); err != nil || ok {
			t.Fatalf("old step accepted or failed: %v", err)
		}
	}
	if ok, left, err := repo.ConsumeRecoveryCode(1, "WRONG234"); err != nil || ok || left != 1 {
		t.Fatalf("wrong code altered state: %v", err)
	}
	var wg sync.WaitGroup
	var steps, codes atomic.Int32
	for range 12 {
		wg.Go(func() {
			ok, err := repo.ConsumeTOTPStep(1, 43)
			if err != nil {
				t.Error(err)
			}
			if ok {
				steps.Add(1)
			}
			ok, left, err := repo.ConsumeRecoveryCode(1, code)
			if err != nil || left != 0 {
				t.Errorf("remaining=%d, error=%v", left, err)
			}
			if ok {
				codes.Add(1)
			}
		})
	}
	wg.Wait()
	if steps.Load() != 1 || codes.Load() != 1 {
		t.Fatalf("successes: steps=%d codes=%d", steps.Load(), codes.Load())
	}
	users, err := repo.GetAllUsers()
	if err != nil || len(users) != 1 || users[0].TOTPLastStep != 43 || len(users[0].TOTPRecoveryHashes) != 0 {
		t.Fatalf("consumption not persisted: %v", err)
	}
	if err := repo.DisableTOTP(1); err != nil {
		t.Fatal(err)
	}
	if ok, err := repo.ConsumeTOTPStep(1, 44); err != nil || ok {
		t.Fatalf("disabled step: ok=%t error=%v", ok, err)
	}
	if err := repo.ReplaceRecoveryCodeHashes(1, []string{string(hash)}); err == nil {
		t.Fatal("replaced recovery codes while disabled")
	}
}
