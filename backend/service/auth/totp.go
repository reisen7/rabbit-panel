package auth

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha1"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base32"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/skip2/go-qrcode"
	"golang.org/x/crypto/bcrypt"

	authmodel "rabbit-panel/model/auth"
	"rabbit-panel/repository/sqlite"
)

const (
	maxPending       = 1024
	maxFailures      = 5
	recoveryAlphabet = "ABCDEFGHJKLMNPQRSTUVWXYZ23456789"
)

var (
	ErrAlreadyEnabled     = errors.New("两步验证已启用")
	ErrNotEnabled         = errors.New("两步验证未启用")
	ErrInvalidCredentials = errors.New("密码或验证码错误")
	ErrInvalidChallenge   = errors.New("验证码无效或已过期")
	ErrStoreFull          = errors.New("两步验证请求过多")
	secretEncoding        = base32.StdEncoding.WithPadding(base32.NoPadding)
)

type loginChallenge struct {
	userID             int
	username           string
	needChangePassword bool
	expiresAt          time.Time
	failures           int
}

type pendingSetup struct {
	tokenHash [32]byte
	secret    string
	expiresAt time.Time
}

type TOTPService struct {
	repo sqlite.IAuthRepository
	gcm  cipher.AEAD
	now  func() time.Time

	// Serialize account transitions without holding the map lock over bcrypt or DB calls.
	accounts   [64]sync.Mutex
	mu         sync.Mutex
	challenges map[[32]byte]loginChallenge
	setups     map[string]pendingSetup
}

func NewTOTPService(repo sqlite.IAuthRepository, dataDir string, now func() time.Time) (*TOTPService, error) {
	key, err := loadOrCreateKey(filepath.Join(dataDir, ".totp_secret_key"))
	if err != nil {
		return nil, fmt.Errorf("初始化两步验证密钥失败: %w", err)
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	gcm, err := cipher.NewGCMWithRandomNonce(block)
	if err != nil {
		return nil, err
	}
	return &TOTPService{
		repo: repo, gcm: gcm, now: now,
		challenges: make(map[[32]byte]loginChallenge), setups: make(map[string]pendingSetup),
	}, nil
}

func loadOrCreateKey(path string) ([]byte, error) {
	read := func() ([]byte, error) {
		data, err := os.ReadFile(path)
		if err != nil {
			return nil, err
		}
		key, err := base64.StdEncoding.DecodeString(strings.TrimSpace(string(data)))
		if err != nil || len(key) != 32 {
			return nil, errors.New("两步验证密钥文件损坏")
		}
		return key, nil
	}
	key, err := read()
	if !errors.Is(err, os.ErrNotExist) {
		return key, err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return nil, err
	}
	key = randomBytes(32)
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if errors.Is(err, os.ErrExist) {
		return read()
	}
	if err != nil {
		return nil, err
	}
	if _, err = f.WriteString(base64.StdEncoding.EncodeToString(key)); err == nil {
		err = f.Sync()
	}
	if err = errors.Join(err, f.Close()); err != nil {
		return nil, errors.Join(err, os.Remove(path))
	}
	return key, nil
}

func randomBytes(n int) []byte {
	b := make([]byte, n)
	rand.Read(b) // Go 1.24+ terminates the process on entropy failure.
	return b
}

func (s *TOTPService) encrypt(username, secret string) string {
	sealed := s.gcm.Seal(nil, nil, []byte(secret), []byte(username))
	return base64.StdEncoding.EncodeToString(sealed)
}

func (s *TOTPService) decrypt(username, encrypted string) (string, error) {
	raw, err := base64.StdEncoding.DecodeString(encrypted)
	if err != nil {
		return "", err
	}
	plain, err := s.gcm.Open(nil, nil, raw, []byte(username))
	return string(plain), err
}

func totpCode(key []byte, step int64) string {
	var counter [8]byte
	binary.BigEndian.PutUint64(counter[:], uint64(step))
	mac := hmac.New(sha1.New, key)
	mac.Write(counter[:])
	sum := mac.Sum(nil)
	offset := sum[len(sum)-1] & 15
	value := binary.BigEndian.Uint32(sum[offset:]) & 0x7fffffff
	return fmt.Sprintf("%06d", value%1_000_000)
}

func matchStep(secret, code string, now time.Time) (int64, bool) {
	key, err := secretEncoding.DecodeString(secret)
	if err != nil || len(key) != 20 || len(code) != 6 || now.Unix() < 0 {
		return 0, false
	}
	current := now.Unix() / 30
	var matched int64
	found := false
	for step := current - 1; step <= current+1; step++ {
		equal := subtle.ConstantTimeCompare([]byte(totpCode(key, step)), []byte(code))
		if step >= 0 && equal == 1 && !found {
			matched, found = step, true
		}
	}
	return matched, found
}

func normalizeRecoveryCode(code string) string {
	code = strings.ToUpper(strings.ReplaceAll(strings.ReplaceAll(code, "-", ""), " ", ""))
	if len(code) != 8 {
		return ""
	}
	for _, ch := range code {
		if !strings.ContainsRune(recoveryAlphabet, ch) {
			return ""
		}
	}
	return code
}

func generateRecoveryCodes() ([]string, []string, error) {
	var codes, hashes []string
	seen := make(map[string]bool)
	for len(codes) < 8 {
		raw := randomBytes(8)
		for i, b := range raw {
			raw[i] = recoveryAlphabet[b&31] // Exactly 32 symbols, no modulo bias.
		}
		code := string(raw)
		if seen[code] {
			continue
		}
		seen[code] = true
		hash, err := bcrypt.GenerateFromPassword(raw, bcrypt.DefaultCost)
		if err != nil {
			return nil, nil, err
		}
		codes = append(codes, code[:4]+"-"+code[4:])
		hashes = append(hashes, string(hash))
	}
	return codes, hashes, nil
}

func (s *TOTPService) accountLock(username string) *sync.Mutex {
	idx := sha256.Sum256([]byte(username))[0]
	return &s.accounts[int(idx)%len(s.accounts)]
}

// Called with mu held. Idle stores are bounded; no background goroutine is needed.
func (s *TOTPService) evictExpired(now time.Time) {
	for key, entry := range s.challenges {
		if !now.Before(entry.expiresAt) {
			delete(s.challenges, key)
		}
	}
	for name, entry := range s.setups {
		if !now.Before(entry.expiresAt) {
			delete(s.setups, name)
		}
	}
}

func (s *TOTPService) invalidate(username string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.setups, username)
	for key, entry := range s.challenges {
		if entry.username == username {
			delete(s.challenges, key)
		}
	}
}

func (s *TOTPService) ChangePassword(username, oldPassword, newPassword string) error {
	lock := s.accountLock(username)
	lock.Lock()
	defer lock.Unlock()
	if err := s.repo.ChangePassword(username, oldPassword, newPassword); err != nil {
		return err
	}
	s.invalidate(username)
	return nil
}

// Recheck the credential snapshot after bcrypt, so concurrent password
// changes and enrollment cannot leave a stale password-only login grant.
func (s *TOTPService) BeginLogin(verified *sqlite.UserRecord) (string, error) {
	lock := s.accountLock(verified.Username)
	lock.Lock()
	defer lock.Unlock()
	user, err := s.repo.GetUser(verified.Username)
	if err != nil {
		return "", err
	}
	if user == nil || user.ID != verified.ID || user.PasswordHash != verified.PasswordHash ||
		user.NeedChangePassword != verified.NeedChangePassword {
		return "", ErrInvalidCredentials
	}
	if !user.TOTPEnabled {
		return "", nil
	}
	token := base64.RawURLEncoding.EncodeToString(randomBytes(32))
	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.now()
	s.evictExpired(now)
	if len(s.challenges) >= maxPending {
		return "", ErrStoreFull
	}
	s.challenges[sha256.Sum256([]byte(token))] = loginChallenge{
		userID: user.ID, username: user.Username, needChangePassword: user.NeedChangePassword,
		expiresAt: now.Add(5 * time.Minute),
	}
	return token, nil
}

type LoginVerification struct {
	Username               string
	NeedChangePassword     bool
	RecoveryCodeUsed       bool
	RecoveryCodesRemaining int
	ChallengeExpired       bool
}

func (s *TOTPService) VerifyLogin(token, code string) (LoginVerification, error) {
	key := sha256.Sum256([]byte(token))
	s.mu.Lock()
	entry, ok := s.challenges[key]
	s.mu.Unlock()
	expired := LoginVerification{ChallengeExpired: true}
	if !ok {
		return expired, ErrInvalidChallenge
	}

	// Recheck after taking the account lock: another request may have
	// consumed or invalidated this challenge while we were waiting.
	lock := s.accountLock(entry.username)
	lock.Lock()
	defer lock.Unlock()
	s.mu.Lock()
	entry, ok = s.challenges[key]
	if !ok || entry.failures >= maxFailures || !s.now().Before(entry.expiresAt) {
		delete(s.challenges, key)
		s.mu.Unlock()
		return expired, ErrInvalidChallenge
	}
	s.mu.Unlock()
	user, err := s.repo.GetUserByID(entry.userID)
	if err != nil {
		return LoginVerification{}, err
	}
	if user == nil || !user.TOTPEnabled || user.Username != entry.username || user.NeedChangePassword != entry.needChangePassword {
		s.invalidate(entry.username)
		return expired, ErrInvalidChallenge
	}
	used, remaining, err := s.consumeFactor(user, code)
	s.mu.Lock()
	defer s.mu.Unlock()
	if errors.Is(err, ErrInvalidCredentials) {
		entry.failures++
		if entry.failures >= maxFailures || !s.now().Before(entry.expiresAt) {
			delete(s.challenges, key)
			return expired, ErrInvalidChallenge
		}
		s.challenges[key] = entry
		return LoginVerification{}, ErrInvalidChallenge
	}
	if err != nil {
		return LoginVerification{}, err
	}
	// The account lock reserved this attempt before expiry. SQLite has now
	// consumed the factor, so crossing the deadline cannot revoke the grant.
	delete(s.challenges, key)
	return LoginVerification{Username: entry.username, NeedChangePassword: entry.needChangePassword,
		RecoveryCodeUsed: used, RecoveryCodesRemaining: remaining}, nil
}

func (s *TOTPService) Setup(username string) (authmodel.TOTPSetupResponse, error) {
	lock := s.accountLock(username)
	lock.Lock()
	defer lock.Unlock()
	var result authmodel.TOTPSetupResponse
	user, err := s.repo.GetUser(username)
	if err != nil {
		return result, err
	}
	if user == nil {
		return result, ErrInvalidCredentials
	}
	if user.TOTPEnabled {
		return result, ErrAlreadyEnabled
	}
	secret := secretEncoding.EncodeToString(randomBytes(20))
	uri := "otpauth://totp/Rabbit%20Panel:" + url.PathEscape(username) + "?secret=" + secret +
		"&issuer=Rabbit%20Panel&algorithm=SHA1&digits=6&period=30"
	png, err := qrcode.Encode(uri, qrcode.Medium, 256)
	if err != nil {
		return result, err
	}
	token := base64.RawURLEncoding.EncodeToString(randomBytes(32))
	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.now()
	s.evictExpired(now)
	if _, exists := s.setups[username]; !exists && len(s.setups) >= maxPending {
		return result, ErrStoreFull
	}
	s.setups[username] = pendingSetup{tokenHash: sha256.Sum256([]byte(token)), secret: secret, expiresAt: now.Add(10 * time.Minute)}
	return authmodel.TOTPSetupResponse{SetupToken: token, Secret: secret, OTPAuthURI: uri,
		QRCode: "data:image/png;base64," + base64.StdEncoding.EncodeToString(png)}, nil
}

func (s *TOTPService) checkPassword(username, password string) (*sqlite.UserRecord, error) {
	user, err := s.repo.GetUser(username)
	if err != nil {
		return nil, err
	}
	if user == nil || s.repo.VerifyPassword(user.ID, password) != nil {
		return nil, ErrInvalidCredentials
	}
	return user, nil
}

func (s *TOTPService) Enable(username string, req authmodel.TOTPEnableRequest) ([]string, error) {
	lock := s.accountLock(username)
	lock.Lock()
	defer lock.Unlock()
	user, err := s.checkPassword(username, req.Password)
	if err != nil {
		return nil, err
	}
	if user.TOTPEnabled {
		return nil, ErrAlreadyEnabled
	}
	s.mu.Lock()
	s.evictExpired(s.now())
	pending, ok := s.setups[username]
	s.mu.Unlock()
	hash := sha256.Sum256([]byte(req.SetupToken))
	if !ok || subtle.ConstantTimeCompare(pending.tokenHash[:], hash[:]) != 1 {
		return nil, ErrInvalidCredentials
	}
	step, valid := matchStep(pending.secret, req.Code, s.now())
	if !valid {
		return nil, ErrInvalidCredentials
	}
	codes, hashes, err := generateRecoveryCodes()
	if err != nil {
		return nil, err
	}
	if !s.now().Before(pending.expiresAt) {
		s.invalidate(username)
		return nil, ErrInvalidCredentials
	}
	if err := s.repo.SaveTOTPConfig(user.ID, s.encrypt(username, pending.secret), hashes, step); err != nil {
		return nil, err
	}
	s.invalidate(username)
	return codes, nil
}

func (s *TOTPService) consumeTOTP(user *sqlite.UserRecord, code string) error {
	if len(code) != 6 {
		return ErrInvalidCredentials
	}
	secret, err := s.decrypt(user.Username, user.TOTPSecretEnc)
	if err != nil {
		return err
	}
	step, valid := matchStep(secret, code, s.now())
	if !valid || step <= user.TOTPLastStep {
		return ErrInvalidCredentials
	}
	ok, err := s.repo.ConsumeTOTPStep(user.ID, step)
	if err != nil {
		return err
	}
	if !ok {
		return ErrInvalidCredentials
	}
	return nil
}

func (s *TOTPService) consumeFactor(user *sqlite.UserRecord, code string) (usedRecovery bool, remaining int, err error) {
	normalized := normalizeRecoveryCode(code)
	if normalized == "" {
		return false, len(user.TOTPRecoveryHashes), s.consumeTOTP(user, code)
	}
	ok, remaining, err := s.repo.ConsumeRecoveryCode(user.ID, normalized)
	if err != nil {
		return false, 0, err
	}
	if !ok {
		return false, remaining, ErrInvalidCredentials
	}
	return true, remaining, nil
}

func (s *TOTPService) Disable(username string, req authmodel.TOTPCredentials) error {
	lock := s.accountLock(username)
	lock.Lock()
	defer lock.Unlock()
	user, err := s.checkPassword(username, req.Password)
	if err != nil {
		return err
	}
	if !user.TOTPEnabled {
		return ErrNotEnabled
	}
	if _, _, err := s.consumeFactor(user, req.Code); err != nil {
		return err
	}
	if err := s.repo.DisableTOTP(user.ID); err != nil {
		return err
	}
	s.invalidate(username)
	return nil
}

func (s *TOTPService) RegenerateRecoveryCodes(username string, req authmodel.TOTPCredentials) ([]string, error) {
	lock := s.accountLock(username)
	lock.Lock()
	defer lock.Unlock()
	user, err := s.checkPassword(username, req.Password)
	if err != nil {
		return nil, err
	}
	if !user.TOTPEnabled {
		return nil, ErrNotEnabled
	}
	if err := s.consumeTOTP(user, req.Code); err != nil {
		return nil, err
	}
	codes, hashes, err := generateRecoveryCodes()
	if err != nil {
		return nil, err
	}
	if err := s.repo.ReplaceRecoveryCodeHashes(user.ID, hashes); err != nil {
		return nil, err
	}
	return codes, nil
}
