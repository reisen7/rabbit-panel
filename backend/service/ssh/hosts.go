package ssh

import (
	"crypto/subtle"
	"errors"
	"fmt"
	"log"
	"net"
	"strconv"
	"strings"
	"time"

	"golang.org/x/crypto/ssh"

	"rabbit-panel/repository/sqlite"
)

// HostKeyMismatchError 表示远端 SSH 主机公钥与本地 TOFU 固定指纹不一致（疑似 MITM 或服务器重装）。
type HostKeyMismatchError struct {
	Host     string
	Port     int
	Expected string
	Got      string
}

func (e *HostKeyMismatchError) Error() string {
	return fmt.Sprintf("SSH 主机密钥变更警告（%s:%d）：期望指纹 %s，实际收到 %s。可能存在中间人攻击；若确认目标主机已重装系统，请先调用 DELETE /api/ssh/known-hosts?host=%s&port=%d 重置指纹后重试",
		e.Host, e.Port, e.Expected, e.Got, e.Host, e.Port)
}

// ListKnownHosts 列出已固定的 SSH 主机公钥记录。
func (s *Service) ListKnownHosts() ([]*sqlite.SshHostKeyRecord, error) {
	if s.repo == nil {
		return []*sqlite.SshHostKeyRecord{}, nil
	}
	return s.repo.ListSshHostKeys()
}

// DeleteKnownHost 移除指定 host:port 的已固定主机公钥（用于服务器重装后重置指纹）。
func (s *Service) DeleteKnownHost(host string, port int) error {
	if s.repo == nil {
		return errors.New("SSH 主机密钥存储未初始化")
	}
	return s.repo.DeleteSshHostKey(host, port)
}

// hostKeyCallback 实现 TOFU（Trust On First Use）主机密钥校验：
// - 首次连接该 host:port 时记录其公钥与 SHA256 指纹到 SQLite；
// - 后续连接恒定时间比对公钥，若发生变更则拒绝连接，防止 MITM 窃取密码与劫持会话。
func (s *Service) hostKeyCallback(host string, port int) ssh.HostKeyCallback {
	normHost := strings.ToLower(strings.TrimSpace(host))
	return func(_ string, _ net.Addr, key ssh.PublicKey) error {
		if s.repo == nil {
			return errors.New("SSH 主机密钥存储未初始化，拒绝连接")
		}
		pubKey := strings.TrimSpace(string(ssh.MarshalAuthorizedKey(key)))
		fingerprint := ssh.FingerprintSHA256(key)

		existing, err := s.repo.GetSshHostKey(normHost, port)
		if err != nil {
			return fmt.Errorf("校验 SSH 主机密钥失败: %w", err)
		}
		if existing == nil {
			if err := s.repo.UpsertSshHostKey(&sqlite.SshHostKeyRecord{
				Host:        normHost,
				Port:        port,
				KeyType:     key.Type(),
				PublicKey:   pubKey,
				Fingerprint: fingerprint,
			}); err != nil {
				return fmt.Errorf("记录 SSH 主机密钥失败: %w", err)
			}
			log.Printf("[SSH] TOFU pinned host key for %s:%d (%s %s)", normHost, port, key.Type(), fingerprint)
			return nil
		}
		if len(existing.PublicKey) != len(pubKey) || subtle.ConstantTimeCompare([]byte(existing.PublicKey), []byte(pubKey)) != 1 {
			return &HostKeyMismatchError{
				Host:     normHost,
				Port:     port,
				Expected: existing.Fingerprint,
				Got:      fingerprint,
			}
		}
		return nil
	}
}

// NewClient 使用用户名/密码建立 SSH 客户端连接，并启用 TOFU 主机密钥校验。
func (s *Service) NewClient(host string, port int, username, password string) (*ssh.Client, error) {
	cfg := &ssh.ClientConfig{
		User:            username,
		Auth:            []ssh.AuthMethod{ssh.Password(password)},
		HostKeyCallback: s.hostKeyCallback(host, port),
		Timeout:         10 * time.Second,
	}
	addr := net.JoinHostPort(host, strconv.Itoa(port))
	return ssh.Dial("tcp", addr, cfg)
}
