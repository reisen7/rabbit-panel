package ssh

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"rabbit-panel/repository/sqlite"
)

// Service 负责节点 SSH 凭证的安全存储与 SSH 会话建立。
// 密码以 AES-GCM 密文落库，密钥独立保存在 data 目录下（0600），
// 不依赖 JWT_SECRET/NODE_SECRET —— 那些密钥在每次启动时可能轮换，会导致已存凭证永久失效。
type Service struct {
	repo sqlite.ISshRepository
	gcm  cipher.AEAD
}

// New 初始化 SSH 服务，加载或生成加密密钥
func New(repo sqlite.ISshRepository, dataDir string) (*Service, error) {
	key, err := loadOrCreateSshKey(filepath.Join(dataDir, ".ssh_secret_key"))
	if err != nil {
		return nil, err
	}
	gcm, err := cipher.NewGCM(mustAesCipher(key))
	if err != nil {
		return nil, err
	}
	return &Service{repo: repo, gcm: gcm}, nil
}

// loadOrCreateSshKey 读取密钥文件；不存在则生成 32 字节随机密钥并落盘（0600）。
// 读取遇到非“文件不存在”错误时立即失败，绝不覆盖可能仍有效的现有密钥。
func loadOrCreateSshKey(path string) ([]byte, error) {
	data, err := os.ReadFile(path)
	if err == nil {
		return decodeSshKey(data, path)
	}
	if !errors.Is(err, os.ErrNotExist) {
		return nil, fmt.Errorf("读取 SSH 密钥失败: %w", err)
	}

	key := make([]byte, 32)
	if _, err := rand.Read(key); err != nil {
		return nil, fmt.Errorf("生成 SSH 密钥失败: %w", err)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return nil, fmt.Errorf("创建 SSH 密钥目录失败: %w", err)
	}

	f, openErr := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if errors.Is(openErr, os.ErrExist) {
		// 并发启动竞争：另一实例已创建密钥，改为读取并校验而非覆盖。
		data, err := os.ReadFile(path)
		if err != nil {
			return nil, fmt.Errorf("读取 SSH 密钥失败: %w", err)
		}
		return decodeSshKey(data, path)
	}
	if openErr != nil {
		return nil, fmt.Errorf("写入 SSH 密钥失败: %w", openErr)
	}

	if err := writeSshKeyFile(f, base64.StdEncoding.EncodeToString(key)); err != nil {
		_ = os.Remove(path)
		return nil, fmt.Errorf("写入 SSH 密钥失败: %w", err)
	}
	return key, nil
}

func decodeSshKey(data []byte, path string) ([]byte, error) {
	if key, err := base64.StdEncoding.DecodeString(stringTrimSpace(data)); err == nil && len(key) == 32 {
		return key, nil
	}
	return nil, fmt.Errorf("SSH 密钥文件损坏: %s", path)
}

func writeSshKeyFile(f *os.File, encodedKey string) error {
	if _, err := f.WriteString(encodedKey); err != nil {
		_ = f.Close()
		return err
	}
	if err := f.Sync(); err != nil {
		_ = f.Close()
		return err
	}
	return f.Close()
}

func mustAesCipher(key []byte) cipher.Block {
	block, err := aes.NewCipher(key)
	if err != nil {
		panic("invalid aes key: " + err.Error())
	}
	return block
}

func stringTrimSpace(b []byte) string {
	start, end := 0, len(b)
	for start < end && (b[start] == ' ' || b[start] == '\n' || b[start] == '\r' || b[start] == '\t') {
		start++
	}
	for end > start && (b[end-1] == ' ' || b[end-1] == '\n' || b[end-1] == '\r' || b[end-1] == '\t') {
		end--
	}
	return string(b[start:end])
}

// encrypt 加密明文密码，nonce 前置拼接后 base64 编码
func (s *Service) encrypt(plaintext string) (string, error) {
	nonce := make([]byte, s.gcm.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return "", err
	}
	return base64.StdEncoding.EncodeToString(s.gcm.Seal(nonce, nonce, []byte(plaintext), nil)), nil
}

// decrypt 解密密文；兼容历史明文数据（解密失败时原样返回）
func (s *Service) decrypt(ciphertext string) (string, error) {
	raw, err := base64.StdEncoding.DecodeString(ciphertext)
	if err != nil {
		return "", fmt.Errorf("SSH 密码数据损坏")
	}
	ns := s.gcm.NonceSize()
	if len(raw) < ns {
		return "", fmt.Errorf("SSH 密码数据损坏")
	}
	plain, err := s.gcm.Open(nil, raw[:ns], raw[ns:], nil)
	if err != nil {
		return "", fmt.Errorf("SSH 密码解密失败（密钥不匹配）")
	}
	return string(plain), nil
}

// ListCredentials 列出某节点下已保存的凭证（不含密码）
func (s *Service) ListCredentials(nodeID string) ([]*sqlite.SshCredentialRecord, error) {
	return s.repo.ListSshCredentials(nodeID)
}

// SaveCredential 加密密码后保存凭证。
// 同一节点下 host+port+username 已存在时更新密码（幂等 upsert），避免重复保存同一用户。
func (s *Service) SaveCredential(nodeID, host string, port int, username, password string) (*sqlite.SshCredentialRecord, error) {
	enc, err := s.encrypt(password)
	if err != nil {
		return nil, err
	}

	existing, err := s.repo.ListSshCredentials(nodeID)
	if err != nil {
		return nil, err
	}
	for _, rec := range existing {
		if rec.Host == host && rec.Port == port && rec.Username == username {
			if err := s.repo.UpdateSshCredentialPassword(rec.ID, enc); err != nil {
				return nil, err
			}
			rec.PasswordEnc = ""
			return rec, nil
		}
	}

	rec := &sqlite.SshCredentialRecord{
		NodeID:      nodeID,
		Host:        host,
		Port:        port,
		Username:    username,
		PasswordEnc: enc,
		CreatedAt:   time.Now(),
	}
	id, err := s.repo.CreateSshCredential(rec)
	if err != nil {
		return nil, err
	}
	rec.ID = id
	rec.PasswordEnc = ""
	return rec, nil
}

// DeleteCredential 删除凭证
func (s *Service) DeleteCredential(id int64) error {
	return s.repo.DeleteSshCredential(id)
}

// CredentialForConnect 读取凭证并解密，供建立连接使用
func (s *Service) CredentialForConnect(id int64) (*sqlite.SshCredentialRecord, string, error) {
	rec, err := s.repo.GetSshCredential(id)
	if err != nil {
		return nil, "", err
	}
	password, err := s.decrypt(rec.PasswordEnc)
	if err != nil {
		return nil, "", err
	}
	return rec, password, nil
}
