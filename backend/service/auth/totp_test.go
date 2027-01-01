package auth

import (
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"golang.org/x/crypto/bcrypt"

	authmodel "rabbit-panel/model/auth"
	"rabbit-panel/repository/sqlite"
)

func TestRFC6238SHA1VectorsMatchSixDigitsAndSkewWindow(t *testing.T) {
	key := []byte("12345678901234567890")
	secret := secretEncoding.EncodeToString(key)
	// RFC 6238 Appendix B, SHA1 column truncated to six decimal digits.
	for _, tc := range []struct {
		unix int64
		code string
	}{
		{59, "287082"}, {1111111109, "081804"}, {1111111111, "050471"},
		{1234567890, "005924"}, {2000000000, "279037"}, {20000000000, "353130"},
	} {
		for offset := int64(-2); offset <= 2; offset++ {
			step, ok := matchStep(secret, tc.code, time.Unix(tc.unix+30*offset, 0))
			want := offset >= -1 && offset <= 1
			if ok != want || ok && step != tc.unix/30 {
				t.Errorf("unix=%d offset=%d: step=%d accepted=%t", tc.unix, offset, step, ok)
			}
		}
	}
	for _, bad := range []string{"", "12345", "1234567", "abcdef", " 287082"} {
		if _, ok := matchStep(secret, bad, time.Unix(59, 0)); ok {
			t.Error("accepted malformed input")
		}
	}
}

func TestTOTPKeyInitializationPreservesExistingInvalidFiles(t *testing.T) {
	for _, isDir := range []bool{false, true} {
		dir := t.TempDir()
		path := filepath.Join(dir, ".totp_secret_key")
		var err error
		if isDir {
			err = os.Mkdir(path, 0700)
		} else {
			err = os.WriteFile(path, []byte("bad-key"), 0600)
		}
		if err != nil {
			t.Fatal(err)
		}
		if _, err := NewTOTPService(nil, dir, time.Now); err == nil {
			t.Fatal("accepted invalid key")
		}
		if info, err := os.Stat(path); err != nil || info.IsDir() != isDir {
			t.Fatalf("existing file replaced: %v", err)
		}
		if !isDir {
			if raw, err := os.ReadFile(path); err != nil || string(raw) != "bad-key" {
				t.Fatalf("corrupt key overwritten: %v", err)
			}
		}
	}
}

func TestTOTPEncryptionSurvivesRestartAndRejectsTampering(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "nested")
	s, err := NewTOTPService(nil, dir, time.Now)
	if err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS != "windows" {
		for name, perm := range map[string]os.FileMode{dir: 0700, filepath.Join(dir, ".totp_secret_key"): 0600} {
			if info, err := os.Stat(name); err != nil || info.Mode().Perm() != perm {
				t.Fatalf("wrong permissions: %v", err)
			}
		}
	}
	secret := secretEncoding.EncodeToString(randomBytes(20))
	enc := s.encrypt("admin", secret)
	if enc == secret || enc == s.encrypt("admin", secret) {
		t.Fatal("plaintext or nonce reuse")
	}
	restarted, err := NewTOTPService(nil, dir, time.Now)
	if err != nil {
		t.Fatal(err)
	}
	if got, err := restarted.decrypt("admin", enc); err != nil || got != secret {
		t.Fatalf("roundtrip failed: %v", err)
	}
	if _, err := restarted.decrypt("other", enc); err == nil {
		t.Fatal("ciphertext not bound to account")
	}
	raw, err := base64.StdEncoding.DecodeString(enc)
	if err != nil {
		t.Fatal(err)
	}
	raw[len(raw)-1] ^= 1
	for _, altered := range []string{base64.StdEncoding.EncodeToString(raw), "", "====", secret} {
		if _, err := restarted.decrypt("admin", altered); err == nil {
			t.Fatal("accepted invalid ciphertext")
		}
	}
}

func TestRecoveryCodesAreUniqueNormalizedAndBcryptHashed(t *testing.T) {
	codes, hashes, err := generateRecoveryCodes()
	if err != nil || len(codes) != 8 || len(hashes) != 8 {
		t.Fatalf("recovery batch: %v", err)
	}
	seen := make(map[string]bool)
	for i, code := range codes {
		norm := normalizeRecoveryCode(strings.ToLower(" " + strings.ReplaceAll(code, "-", " - ") + " "))
		if len(code) != 9 || code[4] != '-' || len(norm) != 8 || norm != code[:4]+code[5:] || seen[norm] {
			t.Fatal("invalid or repeated recovery code")
		}
		seen[norm] = true
		if cost, err := bcrypt.Cost([]byte(hashes[i])); err != nil || cost != bcrypt.DefaultCost {
			t.Fatalf("hash cost: %d error=%v", cost, err)
		}
	}
	if err := bcrypt.CompareHashAndPassword([]byte(hashes[0]), []byte(normalizeRecoveryCode(codes[0]))); err != nil {
		t.Fatal(err)
	}
	for _, bad := range []string{"A", "ABCD-01IO", "ABCD-2345X", "ABCD_2345"} {
		if normalizeRecoveryCode(bad) != "" {
			t.Error("malformed recovery code accepted")
		}
	}
}

func newTOTPFixture(t *testing.T, now *time.Time) (*TOTPService, *sqlite.UserRecord) {
	t.Helper()
	dir := t.TempDir()
	repo, err := sqlite.New(filepath.Join(dir, "users.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { repo.Close() })
	hash, err := bcrypt.GenerateFromPassword([]byte("password"), bcrypt.MinCost)
	if err != nil {
		t.Fatal(err)
	}
	if err := repo.CreateUserWithFlags("a /b", string(hash), false); err != nil {
		t.Fatal(err)
	}
	s, err := NewTOTPService(repo, dir, func() time.Time { return *now })
	if err != nil {
		t.Fatal(err)
	}
	user, err := repo.GetUser("a /b")
	if err != nil || user == nil {
		t.Fatalf("get user: %v", err)
	}
	return s, user
}

func TestLoginChallengeSingleUseLockoutExpiryAndBound(t *testing.T) {
	now := time.Unix(1234567890, 0)
	s, u := newTOTPFixture(t, &now)
	var hashes []string
	codes := []string{"ABCD2345", "ABCD6789"}
	for _, code := range codes {
		hash, err := bcrypt.GenerateFromPassword([]byte(code), bcrypt.MinCost)
		if err != nil {
			t.Fatal(err)
		}
		hashes = append(hashes, string(hash))
	}
	if err := s.repo.SaveTOTPConfig(u.ID, s.encrypt(u.Username, secretEncoding.EncodeToString(randomBytes(20))), hashes, 1); err != nil {
		t.Fatal(err)
	}
	begin := func() string {
		t.Helper()
		token, err := s.BeginLogin(u)
		if err != nil || len(token) != 43 || strings.Contains(token, ".") {
			t.Fatalf("bad challenge: %v", err)
		}
		if _, ok := s.challenges[sha256.Sum256([]byte(token))]; !ok {
			t.Fatal("challenge not keyed by digest")
		}
		return token
	}
	reject := func(token string, expired bool) {
		t.Helper()
		result, err := s.VerifyLogin(token, "bad")
		if !errors.Is(err, ErrInvalidChallenge) || result.ChallengeExpired != expired {
			t.Fatalf("expired=%t, want %t, err=%v", result.ChallengeExpired, expired, err)
		}
	}
	token := begin()
	var wins atomic.Int32
	var wg sync.WaitGroup
	for _, code := range codes {
		wg.Go(func() {
			result, err := s.VerifyLogin(token, code)
			if err == nil {
				wins.Add(1)
				if !result.RecoveryCodeUsed || result.RecoveryCodesRemaining != 1 {
					t.Error("wrong recovery state")
				}
			} else if !result.ChallengeExpired {
				t.Error("concurrent reuse not expired")
			}
		})
	}
	wg.Wait()
	if wins.Load() != 1 {
		t.Fatalf("success count=%d", wins.Load())
	}
	reject(token, true)
	token = begin()
	for i := 1; i <= 6; i++ {
		reject(token, i >= 5)
	}
	token = begin()
	now = now.Add(5 * time.Minute)
	reject(token, true)
	for range maxPending {
		begin()
	}
	if _, err := s.BeginLogin(u); !errors.Is(err, ErrStoreFull) {
		t.Fatalf("capacity error=%v", err)
	}
	now = now.Add(5 * time.Minute)
	begin()
	if len(s.challenges) != 1 {
		t.Fatal("expired challenges retained")
	}
}

func TestSetupReplacesPriorTokenAndExpiresAtTenMinutes(t *testing.T) {
	now := time.Unix(1234567890, 0)
	s, u := newTOTPFixture(t, &now)
	setup := func() authmodel.TOTPSetupResponse {
		t.Helper()
		resp, err := s.Setup(u.Username)
		if err != nil {
			t.Fatal(err)
		}
		if len(resp.Secret) != 32 || strings.Contains(resp.Secret, "=") || resp.OTPAuthURI != "otpauth://totp/Rabbit%20Panel:a%20%2Fb?secret="+resp.Secret+"&issuer=Rabbit%20Panel&algorithm=SHA1&digits=6&period=30" ||
			!strings.HasPrefix(resp.QRCode, "data:image/png;base64,iVBOR") {
			t.Fatal("invalid setup payload")
		}
		if s.setups[u.Username].tokenHash != sha256.Sum256([]byte(resp.SetupToken)) {
			t.Fatal("setup digest mismatch")
		}
		return resp
	}
	first, second := setup(), setup()
	if len(s.setups) != 1 || first.SetupToken == second.SetupToken || first.Secret == second.Secret {
		t.Fatal("setup was not replaced")
	}
	reject := func(token string) {
		t.Helper()
		key, err := secretEncoding.DecodeString(second.Secret)
		if err != nil {
			t.Fatal(err)
		}
		req := authmodel.TOTPEnableRequest{SetupToken: token, TOTPCredentials: authmodel.TOTPCredentials{Password: "password", Code: totpCode(key, now.Unix()/30)}}
		if _, err := s.Enable(u.Username, req); !errors.Is(err, ErrInvalidCredentials) {
			t.Fatalf("invalid setup accepted: %v", err)
		}
	}
	reject(first.SetupToken)
	now = now.Add(10 * time.Minute)
	reject(second.SetupToken)
	if len(s.setups) != 0 {
		t.Fatal("expired setup retained")
	}
}

func TestDisableWithAuthenticatorRejectsReplayAndInvalidatesChallenges(t *testing.T) {
	now := time.Unix(1234567890, 0)
	s, user := newTOTPFixture(t, &now)
	key := []byte("12345678901234567890")
	enc := s.encrypt(user.Username, secretEncoding.EncodeToString(key))
	if err := s.repo.SaveTOTPConfig(user.ID, enc, []string{}, now.Unix()/30); err != nil {
		t.Fatal(err)
	}
	token, err := s.BeginLogin(user)
	if err != nil || token == "" {
		t.Fatalf("challenge: %v", err)
	}
	req := authmodel.TOTPCredentials{Password: "password", Code: totpCode(key, now.Unix()/30)}
	if err := s.Disable(user.Username, req); !errors.Is(err, ErrInvalidCredentials) {
		t.Fatalf("replayed enrollment step: %v", err)
	}
	now = now.Add(30 * time.Second)
	req.Code = totpCode(key, now.Unix()/30)
	if err := s.Disable(user.Username, req); err != nil {
		t.Fatal(err)
	}
	if len(s.challenges) != 0 {
		t.Fatal("challenge survived disable")
	}
}

// Advance the injected clock inside the repository call, after challenge admission.
type slowRecoveryRepo struct {
	sqlite.IAuthRepository
	now *time.Time
}

func (r slowRecoveryRepo) ConsumeRecoveryCode(id int, code string) (bool, int, error) {
	*r.now = r.now.Add(2 * time.Second)
	return r.IAuthRepository.ConsumeRecoveryCode(id, code)
}

func TestLoginChallengeExpiryDuringRecovery(t *testing.T) {
	const code = "ABCD2345"
	hash, err := bcrypt.GenerateFromPassword([]byte(code), bcrypt.MinCost)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name          string
		offset        time.Duration
		input         string
		wantRemaining int
	}{
		{"valid code finishes after expiry", -time.Second, code, 0},
		{"expired before submission", time.Second, code, 1},
		{"invalid code finishes after expiry", -time.Second, "ABCD6789", 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			now := time.Unix(1234567890, 0)
			s, user := newTOTPFixture(t, &now)
			secret := s.encrypt(user.Username, secretEncoding.EncodeToString(randomBytes(20)))
			if err := s.repo.SaveTOTPConfig(user.ID, secret, []string{string(hash)}, 1); err != nil {
				t.Fatal(err)
			}
			token, err := s.BeginLogin(user)
			if err != nil || token == "" {
				t.Fatalf("begin login: %v", err)
			}
			s.repo = slowRecoveryRepo{s.repo, &now}
			submitted := now.Add(5*time.Minute + tc.offset)
			now = submitted
			result, err := s.VerifyLogin(token, tc.input)
			if tc.wantRemaining == 0 {
				if err != nil || result.Username != user.Username || !result.RecoveryCodeUsed || result.RecoveryCodesRemaining != 0 || result.ChallengeExpired {
					t.Errorf("final code must grant login: result=%+v err=%v", result, err)
				}
			} else if !errors.Is(err, ErrInvalidChallenge) || !result.ChallengeExpired {
				t.Errorf("expected expired challenge: result=%+v err=%v", result, err)
			}
			if tc.offset > 0 && now != submitted {
				t.Error("expired challenge reached recovery verification")
			}
			stored, err := s.repo.GetUserByID(user.ID)
			if err != nil || stored == nil {
				t.Fatalf("get user: %v", err)
			}
			if got := len(stored.TOTPRecoveryHashes); got != tc.wantRemaining {
				t.Errorf("remaining recovery codes=%d, want %d", got, tc.wantRemaining)
			}
			if len(s.challenges) != 0 {
				t.Fatal("completed or expired challenge retained")
			}
		})
	}
}
