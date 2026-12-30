package https

import (
	"crypto/tls"
	"crypto/x509"
	"encoding/pem"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestTLSDisabledSkipPrepare(t *testing.T) {
	tc := TLSConfig{Enabled: false}
	if err := tc.Prepare(); err != nil {
		t.Fatalf("Prepare with TLS disabled should not fail: %v", err)
	}
	if tc.Config() != nil {
		t.Fatal("TLS config should stay nil when disabled")
	}
}

func TestPrepareFailsWithoutCertificate(t *testing.T) {
	dir := t.TempDir()
	tc := TLSConfig{
		Enabled:  true,
		CertFile: filepath.Join(dir, "server.crt"),
		KeyFile:  filepath.Join(dir, "server.key"),
	}
	err := tc.Prepare()
	if err == nil {
		t.Fatal("expected error when certificate is missing and self-signed disabled")
	}
	if !strings.Contains(err.Error(), "TLS_SELF_SIGNED") {
		t.Fatalf("error should hint TLS_SELF_SIGNED, got: %v", err)
	}
}

func TestPrepareGeneratesSelfSignedCertificate(t *testing.T) {
	dir := t.TempDir()
	tc := TLSConfig{
		Enabled:    true,
		SelfSigned: true,
		CertFile:   filepath.Join(dir, "certs", "server.crt"),
		KeyFile:    filepath.Join(dir, "certs", "server.key"),
		Hosts:      []string{"panel.example.com", "10.0.0.5"},
	}
	if err := tc.Prepare(); err != nil {
		t.Fatalf("Prepare failed: %v", err)
	}
	if tc.Config() == nil {
		t.Fatal("TLS config should be ready")
	}
	if tc.Config().MinVersion != tls.VersionTLS12 {
		t.Fatalf("unexpected min TLS version: %x", tc.Config().MinVersion)
	}
	// 必须禁用 h2，否则容器终端的 WebSocket 升级会失败
	if len(tc.Config().NextProtos) != 1 || tc.Config().NextProtos[0] != "http/1.1" {
		t.Fatalf("NextProtos should be http/1.1 only, got %v", tc.Config().NextProtos)
	}

	raw, err := os.ReadFile(tc.CertFile)
	if err != nil {
		t.Fatalf("read cert: %v", err)
	}
	block, _ := pem.Decode(raw)
	if block == nil {
		t.Fatal("cert file is not PEM")
	}
	cert, err := x509.ParseCertificate(block.Bytes)
	if err != nil {
		t.Fatalf("parse cert: %v", err)
	}
	if cert.Subject.CommonName != "panel.example.com" {
		t.Fatalf("unexpected CN: %s", cert.Subject.CommonName)
	}
	if len(cert.IPAddresses) == 0 {
		t.Fatal("IP SAN missing")
	}
	ipFound := false
	for _, ip := range cert.IPAddresses {
		if ip.String() == "10.0.0.5" {
			ipFound = true
		}
	}
	if !ipFound {
		t.Fatalf("IP SAN 10.0.0.5 missing: %v", cert.IPAddresses)
	}
	found := false
	for _, name := range cert.DNSNames {
		if name == "panel.example.com" {
			found = true
		}
	}
	if !found {
		t.Fatalf("DNS SAN missing: %v", cert.DNSNames)
	}

	info, err := os.Stat(tc.KeyFile)
	if err != nil {
		t.Fatalf("stat key: %v", err)
	}
	// Windows 不支持 Unix 权限位，跳过该断言
	if runtime.GOOS != "windows" && info.Mode().Perm() != 0o600 {
		t.Fatalf("private key should be 0600, got %v", info.Mode().Perm())
	}

	// 重复 Prepare 应复用已有证书而不是重新生成
	first, _ := os.ReadFile(tc.KeyFile)
	tc2 := tc
	if err := tc2.Prepare(); err != nil {
		t.Fatalf("second Prepare failed: %v", err)
	}
	second, _ := os.ReadFile(tc.KeyFile)
	if string(first) != string(second) {
		t.Fatal("existing certificate should be reused")
	}
}

// TLS_HOSTS 变化后应重新签发自签证书，否则新增域名/IP 不在 SAN 里。
func TestSelfSignedCertReissuedWhenHostsChange(t *testing.T) {
	dir := t.TempDir()
	tc := TLSConfig{
		Enabled:    true,
		SelfSigned: true,
		CertFile:   filepath.Join(dir, "server.crt"),
		KeyFile:    filepath.Join(dir, "server.key"),
		Hosts:      []string{"panel.example.com"},
	}
	if err := tc.Prepare(); err != nil {
		t.Fatalf("first Prepare failed: %v", err)
	}
	first, err := os.ReadFile(tc.KeyFile)
	if err != nil {
		t.Fatalf("read key: %v", err)
	}

	tc2 := tc
	tc2.Hosts = []string{"panel.example.com", "new.example.com"}
	if err := tc2.Prepare(); err != nil {
		t.Fatalf("second Prepare failed: %v", err)
	}
	second, err := os.ReadFile(tc2.KeyFile)
	if err != nil {
		t.Fatalf("read key: %v", err)
	}
	if string(first) == string(second) {
		t.Fatal("certificate should be reissued after TLS_HOSTS changed")
	}

	raw, err := os.ReadFile(tc2.CertFile)
	if err != nil {
		t.Fatalf("read cert: %v", err)
	}
	block, _ := pem.Decode(raw)
	if block == nil {
		t.Fatal("cert file is not PEM")
	}
	cert, err := x509.ParseCertificate(block.Bytes)
	if err != nil {
		t.Fatalf("parse cert: %v", err)
	}
	found := false
	for _, name := range cert.DNSNames {
		if name == "new.example.com" {
			found = true
		}
	}
	if !found {
		t.Fatalf("new host missing from SAN: %v", cert.DNSNames)
	}

	// 主机列表未变化时不应重复签发
	third, err := os.ReadFile(tc2.KeyFile)
	if err != nil {
		t.Fatalf("read key: %v", err)
	}
	tc3 := tc2
	if err := tc3.Prepare(); err != nil {
		t.Fatalf("third Prepare failed: %v", err)
	}
	fourth, err := os.ReadFile(tc3.KeyFile)
	if err != nil {
		t.Fatalf("read key: %v", err)
	}
	if string(third) != string(fourth) {
		t.Fatal("certificate should be reused when hosts did not change")
	}
}

// 标记文件存在但证书已被用户替换（指纹对不上）时，不得覆盖用户证书。
func TestReplacedCertificateNotOverwritten(t *testing.T) {
	dir := t.TempDir()
	certFile := filepath.Join(dir, "server.crt")
	keyFile := filepath.Join(dir, "server.key")

	// 面板先生成自签证书，留下带指纹的标记文件
	tc := TLSConfig{
		Enabled:    true,
		SelfSigned: true,
		CertFile:   certFile,
		KeyFile:    keyFile,
		Hosts:      []string{"original.example.com"},
	}
	if err := tc.Prepare(); err != nil {
		t.Fatalf("first Prepare failed: %v", err)
	}
	if !fileExists(tc.hostsMarkerPath()) {
		t.Fatal("marker file should exist after self-signed generation")
	}

	// 用户直接把自备证书覆盖到同一路径（标记文件残留）
	if err := GenerateSelfSignedCert(certFile, keyFile, []string{"user-provided.example.com"}); err != nil {
		t.Fatalf("generate user cert: %v", err)
	}
	before, err := os.ReadFile(keyFile)
	if err != nil {
		t.Fatalf("read key: %v", err)
	}

	// 即便 TLS_HOSTS 变化、且开启了自签，也不能覆盖用户证书
	tc2 := tc
	tc2.Hosts = []string{"another.example.com"}
	if err := tc2.Prepare(); err != nil {
		t.Fatalf("second Prepare failed: %v", err)
	}
	after, err := os.ReadFile(keyFile)
	if err != nil {
		t.Fatalf("read key: %v", err)
	}
	if string(before) != string(after) {
		t.Fatal("replaced certificate must not be overwritten even when marker file exists")
	}
}

// 旧格式标记文件（只有主机列表）应被识别为面板生成，并补上证书指纹。
func TestLegacyMarkerUpgradedWithFingerprint(t *testing.T) {
	dir := t.TempDir()
	tc := TLSConfig{
		Enabled:    true,
		SelfSigned: true,
		CertFile:   filepath.Join(dir, "server.crt"),
		KeyFile:    filepath.Join(dir, "server.key"),
		Hosts:      []string{"legacy.example.com"},
	}
	if err := tc.Prepare(); err != nil {
		t.Fatalf("first Prepare failed: %v", err)
	}

	// 退回旧格式：只保留主机列表那一行
	legacy := strings.Join(sortedHosts(tc.certificateHosts()), ",")
	if err := os.WriteFile(tc.hostsMarkerPath(), []byte(legacy), 0o644); err != nil {
		t.Fatalf("write legacy marker: %v", err)
	}

	if err := tc.Prepare(); err != nil {
		t.Fatalf("second Prepare failed: %v", err)
	}
	if got := tc.markerFingerprint(); got == "" {
		t.Fatal("legacy marker should be upgraded with a certificate fingerprint")
	}

	leaf, err := readLeaf(tc.CertFile)
	if err != nil {
		t.Fatalf("read leaf: %v", err)
	}
	if got := tc.markerFingerprint(); got != certFingerprint(leaf) {
		t.Fatalf("fingerprint = %q, want %q", got, certFingerprint(leaf))
	}
	// 升级后主机列表仍然保留，不应触发重签
	if got := markerHosts(readMarkerFile(t, tc)); got != legacy {
		t.Fatalf("hosts in marker = %q, want %q", got, legacy)
	}
}

func readMarkerFile(t *testing.T, tc TLSConfig) string {
	t.Helper()
	data, err := os.ReadFile(tc.hostsMarkerPath())
	if err != nil {
		t.Fatalf("read marker: %v", err)
	}
	return string(data)
}

// 用户自备证书不应被面板覆盖，即使开启了 TLS_SELF_SIGNED。
func TestExternalCertificateNotOverwritten(t *testing.T) {
	dir := t.TempDir()
	certFile := filepath.Join(dir, "server.crt")
	keyFile := filepath.Join(dir, "server.key")
	if err := GenerateSelfSignedCert(certFile, keyFile, []string{"external.example.com"}); err != nil {
		t.Fatalf("generate: %v", err)
	}
	before, err := os.ReadFile(keyFile)
	if err != nil {
		t.Fatalf("read key: %v", err)
	}

	// 没有 .hosts 标记文件 = 不是面板生成的证书
	tc := TLSConfig{
		Enabled:    true,
		SelfSigned: true,
		CertFile:   certFile,
		KeyFile:    keyFile,
		Hosts:      []string{"totally-different.example.com"},
	}
	if err := tc.Prepare(); err != nil {
		t.Fatalf("Prepare failed: %v", err)
	}
	after, err := os.ReadFile(keyFile)
	if err != nil {
		t.Fatalf("read key: %v", err)
	}
	if string(before) != string(after) {
		t.Fatal("external certificate must not be overwritten")
	}
}

func TestPartialTLSPairIsRejectedWithoutChangingExistingFile(t *testing.T) {
	for _, existing := range []string{"server.crt", "server.key"} {
		t.Run(existing, func(t *testing.T) {
			dir := t.TempDir()
			tc := TLSConfig{Enabled: true, SelfSigned: true, CertFile: filepath.Join(dir, "server.crt"), KeyFile: filepath.Join(dir, "server.key")}
			path := filepath.Join(dir, existing)
			if err := os.WriteFile(path, []byte("external"), 0600); err != nil {
				t.Fatal(err)
			}
			if err := tc.Prepare(); err == nil || !strings.Contains(err.Error(), "不完整") {
				t.Fatalf("expected incomplete-pair error, got %v", err)
			}
			if got, err := os.ReadFile(path); err != nil || string(got) != "external" {
				t.Fatalf("existing file changed: %q, %v", got, err)
			}
			if entries, err := os.ReadDir(dir); err != nil || len(entries) != 1 {
				t.Fatalf("unexpected files: %v, %v", entries, err)
			}
		})
	}
}

func TestInvalidMarkerDoesNotAuthorizeRenewal(t *testing.T) {
	dir := t.TempDir()
	tc := TLSConfig{Enabled: true, SelfSigned: true, CertFile: filepath.Join(dir, "server.crt"), KeyFile: filepath.Join(dir, "server.key")}
	if err := GenerateSelfSignedCert(tc.CertFile, tc.KeyFile, []string{"external.example"}); err != nil {
		t.Fatal(err)
	}
	before, err := os.ReadFile(tc.KeyFile)
	if err != nil {
		t.Fatal(err)
	}
	for _, marker := range []string{"", "legacy.example", "fingerprint=\nhosts=external.example"} {
		if err := os.WriteFile(tc.hostsMarkerPath(), []byte(marker), 0644); err != nil {
			t.Fatal(err)
		}
		if err := tc.Prepare(); err != nil {
			t.Fatal(err)
		}
		if got, err := os.ReadFile(tc.KeyFile); err != nil || string(got) != string(before) {
			t.Fatalf("marker %q caused replacement: %v", marker, err)
		}
	}
}

func TestTLSKeyInstallFailureRollsBackCertificate(t *testing.T) {
	dir := t.TempDir()
	cert, key := filepath.Join(dir, "server.crt"), filepath.Join(dir, "server.key")
	if err := GenerateSelfSignedCert(cert, key, []string{"original.example"}); err != nil {
		t.Fatal(err)
	}
	staged, err := stageTLSFile(cert, []byte("replacement"), 0644)
	if err != nil {
		t.Fatal(err)
	}
	if err := replaceTLSPair(cert, key, staged, filepath.Join(dir, "missing-key")); err == nil {
		t.Fatal("missing staged key succeeded")
	}
	if _, err := tls.LoadX509KeyPair(cert, key); err != nil {
		t.Fatalf("original pair no longer valid: %v", err)
	}
	if entries, err := os.ReadDir(dir); err != nil || len(entries) != 2 {
		t.Fatalf("unexpected files: %v, %v", entries, err)
	}
}

func TestInvalidStagedPairIsNeverInstalled(t *testing.T) {
	dir := t.TempDir()
	cert, key := filepath.Join(dir, "server.crt"), filepath.Join(dir, "server.key")
	if err := installTLSPair(cert, key, []byte("invalid"), []byte("invalid")); err == nil {
		t.Fatal("invalid staged pair succeeded")
	}
	if entries, err := os.ReadDir(dir); err != nil || len(entries) != 0 {
		t.Fatalf("unexpected files: %v, %v", entries, err)
	}
}

func TestTLSStatFailureDoesNotCreateCounterpart(t *testing.T) {
	dir := t.TempDir()
	tc := TLSConfig{Enabled: true, SelfSigned: true, CertFile: filepath.Join(dir, "server.crt"), KeyFile: filepath.Join(dir, "invalid\x00key")}
	if err := tc.Prepare(); err == nil || !strings.Contains(err.Error(), "检查 TLS 文件") {
		t.Fatalf("expected stat failure, got %v", err)
	}
	if entries, err := os.ReadDir(dir); err != nil || len(entries) != 0 {
		t.Fatalf("files created after stat failure: %v, %v", entries, err)
	}
}
