package update

import (
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
)

func isValidSHA256Hex(sha string) bool {
	if len(sha) != 64 {
		return false
	}
	for _, c := range sha {
		if !(c >= '0' && c <= '9' || c >= 'a' && c <= 'f') {
			return false
		}
	}
	return true
}

func requireManifestSHA(manifest *Manifest, archKey string) (string, error) {
	sha := strings.ToLower(strings.TrimSpace(manifest.SHA256[archKey]))
	if !isValidSHA256Hex(sha) {
		return "", fmt.Errorf("manifest missing valid sha256 for %s, refusing to update", archKey)
	}
	return sha, nil
}

func findBinaryAsset(assets map[string]string) (string, string, string, error) {
	arch, err := currentReleaseArch()
	if err != nil {
		return "", "", "", err
	}
	downloadURL, ok := assets[arch]
	downloadURL = sanitizeManifestValue(downloadURL)
	if !ok || downloadURL == "" {
		return "", "", "", fmt.Errorf("no release asset found for %s", arch)
	}
	assetName, err := validateAssetDownloadURL(downloadURL)
	if err != nil {
		return "", "", "", err
	}
	return downloadURL, assetName, arch, nil
}

// validateAssetDownloadURL 强制二进制下载地址为 HTTPS 且位于受信的官方发布域名白名单内，
// 同时校验提取出的文件名不含路径穿越字符。
func validateAssetDownloadURL(rawURL string) (string, error) {
	parsed, err := url.Parse(rawURL)
	if err != nil {
		return "", fmt.Errorf("invalid release asset url: %w", err)
	}
	if !strings.EqualFold(parsed.Scheme, "https") {
		return "", fmt.Errorf("release asset url must use https: %s", rawURL)
	}
	if parsed.User != nil {
		return "", fmt.Errorf("release asset url must not contain userinfo")
	}
	host := strings.ToLower(strings.TrimSpace(parsed.Hostname()))
	if !isAllowedAssetHost(host) {
		return "", fmt.Errorf("release asset host %q is not in trusted allowlist", host)
	}
	assetName := path.Base(parsed.Path)
	if assetName == "" || assetName == "." || assetName == ".." || assetName == "/" ||
		strings.ContainsAny(assetName, `/\`) || strings.Contains(assetName, "..") {
		return "", fmt.Errorf("invalid release asset filename: %q", assetName)
	}
	return assetName, nil
}

func isAllowedAssetHost(host string) bool {
	if host == "" {
		return false
	}
	switch host {
	case "github.com",
		"objects.githubusercontent.com",
		"release-assets.githubusercontent.com",
		"github-releases.githubusercontent.com":
		return true
	}
	if extra := strings.TrimSpace(os.Getenv("RABBIT_UPDATE_ALLOWED_HOSTS")); extra != "" {
		for _, item := range strings.Split(extra, ",") {
			if h := strings.ToLower(strings.TrimSpace(item)); h != "" && h == host {
				return true
			}
		}
	}
	return false
}

// validateUpdateVersion 校验版本号字符串不含换行或 shell 特殊字符。
func validateUpdateVersion(version string) error {
	v := strings.TrimSpace(version)
	if v == "" || len(v) > 64 {
		return fmt.Errorf("invalid update version: %q", version)
	}
	for _, r := range v {
		isOK := (r >= '0' && r <= '9') ||
			(r >= 'a' && r <= 'z') ||
			(r >= 'A' && r <= 'Z') ||
			r == '.' || r == '-' || r == '_' || r == '+'
		if !isOK {
			return fmt.Errorf("invalid character in update version: %q", version)
		}
	}
	return nil
}

// isPathWithinDir 确认 targetPath 严格位于 baseDir 内部（拒绝穿越到外部路径）。
func isPathWithinDir(targetPath, baseDir string) bool {
	absBase, err := filepath.Abs(baseDir)
	if err != nil {
		return false
	}
	absTarget, err := filepath.Abs(targetPath)
	if err != nil {
		return false
	}
	rel, err := filepath.Rel(absBase, absTarget)
	if err != nil {
		return false
	}
	if rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) || filepath.IsAbs(rel) {
		return false
	}
	return true
}

func fileSHA256(filePath string) (string, error) {
	f, err := os.Open(filePath)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// manifestSigningPayload 构造规范、确定性的 manifest 签名原文，供 Ed25519 签发与验签共用。
func manifestSigningPayload(m *Manifest) []byte {
	keys := make([]string, 0, len(m.SHA256))
	for k := range m.SHA256 {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	var b strings.Builder
	b.WriteString("rabbit-panel-manifest-v1\n")
	b.WriteString("version=")
	b.WriteString(strings.TrimSpace(m.Version))
	b.WriteByte('\n')
	for _, k := range keys {
		b.WriteString(k)
		b.WriteByte('=')
		b.WriteString(strings.ToLower(strings.TrimSpace(m.SHA256[k])))
		b.WriteByte('=')
		b.WriteString(sanitizeManifestValue(m.Assets[k]))
		b.WriteByte('\n')
	}
	return []byte(b.String())
}

// SignManifest 使用 Ed25519 私钥为 manifest 生成 base64 签名。
func SignManifest(m *Manifest, privKey ed25519.PrivateKey) string {
	sig := ed25519.Sign(privKey, manifestSigningPayload(m))
	return base64.StdEncoding.EncodeToString(sig)
}

// VerifyManifestSignature 使用 Ed25519 公钥校验 manifest 签名。
func VerifyManifestSignature(m *Manifest, pubKey ed25519.PublicKey) error {
	if m == nil {
		return errors.New("manifest is nil")
	}
	if len(pubKey) != ed25519.PublicKeySize {
		return errors.New("invalid ed25519 public key size")
	}
	rawSig := strings.TrimSpace(m.Signature)
	if rawSig == "" {
		return errors.New("manifest missing cryptographic signature, refusing to update")
	}
	sig, err := base64.StdEncoding.DecodeString(rawSig)
	if err != nil || len(sig) != ed25519.SignatureSize {
		return errors.New("manifest signature format invalid, refusing to update")
	}
	if !ed25519.Verify(pubKey, manifestSigningPayload(m), sig) {
		return errors.New("manifest signature verification failed, refusing to update")
	}
	return nil
}

func (s *Service) resolveUpdatePublicKey() (ed25519.PublicKey, bool, error) {
	raw := strings.TrimSpace(os.Getenv("RABBIT_UPDATE_PUBLIC_KEY"))
	if raw == "" {
		raw = strings.TrimSpace(s.manifestPublicKey)
	}
	if raw == "" {
		return nil, false, nil
	}
	if len(raw) == ed25519.PublicKeySize*2 {
		if decoded, err := hex.DecodeString(raw); err == nil && len(decoded) == ed25519.PublicKeySize {
			return ed25519.PublicKey(decoded), true, nil
		}
	}
	decoded, err := base64.StdEncoding.DecodeString(raw)
	if err != nil || len(decoded) != ed25519.PublicKeySize {
		return nil, false, errors.New("invalid update manifest public key configuration")
	}
	return ed25519.PublicKey(decoded), true, nil
}

func (s *Service) verifyManifestForUpdate(m *Manifest) error {
	pubKey, configured, err := s.resolveUpdatePublicKey()
	if err != nil {
		return err
	}
	if !configured {
		return nil
	}
	return VerifyManifestSignature(m, pubKey)
}

func currentReleaseArch() (string, error) {
	if runtime.GOOS != "linux" {
		return "", fmt.Errorf("binary auto update only supports linux, current os is %s", runtime.GOOS)
	}
	switch runtime.GOARCH {
	case "amd64":
		return "linux-amd64", nil
	case "arm64":
		return "linux-arm64", nil
	case "arm":
		return "linux-armv7", nil
	default:
		return "", fmt.Errorf("unsupported architecture: %s", runtime.GOARCH)
	}
}

func sanitizeManifestValue(value string) string {
	value = strings.TrimSpace(value)
	value = strings.Trim(value, `"'`)
	return value
}
