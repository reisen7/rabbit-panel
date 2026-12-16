package update

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/hex"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	filerepo "rabbit-panel/repository/file"
)

type stubUpdateFileRepo struct {
	filerepo.Repository
	rec *filerepo.UpdateSettingsRecord
}

func (r *stubUpdateFileRepo) LoadUpdateSettings() (*filerepo.UpdateSettingsRecord, error) {
	if r.rec == nil {
		return &filerepo.UpdateSettingsRecord{}, nil
	}
	cp := *r.rec
	return &cp, nil
}

func (r *stubUpdateFileRepo) SaveUpdateSettings(settings *filerepo.UpdateSettingsRecord) error {
	cp := *settings
	r.rec = &cp
	return nil
}

func TestManifestEd25519SignatureVerification(t *testing.T) {
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	otherPub, _, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}

	m := &Manifest{
		Version: "v2.4.0",
		Assets: map[string]string{
			"linux-amd64": "https://github.com/reisen7/rabbit-panel/releases/download/v2.4.0/rabbit-panel-linux-amd64-v2.4.0",
		},
		SHA256: map[string]string{
			"linux-amd64": strings.Repeat("ab", 32),
		},
	}

	// 未签名时在配置公钥后必须被拒绝
	if err := VerifyManifestSignature(m, pub); err == nil {
		t.Fatal("unsigned manifest must be rejected")
	}

	m.Signature = SignManifest(m, priv)
	if err := VerifyManifestSignature(m, pub); err != nil {
		t.Fatalf("valid signed manifest rejected: %v", err)
	}

	// 错误公钥必须拒绝
	if err := VerifyManifestSignature(m, otherPub); err == nil {
		t.Fatal("wrong public key must fail verification")
	}

	// 篡改版本号或 SHA256 或资产 URL 必须拒绝
	tampered := *m
	tampered.Version = "v2.4.1"
	if err := VerifyManifestSignature(&tampered, pub); err == nil {
		t.Fatal("tampered version must fail verification")
	}

	tamperedSHA := *m
	tamperedSHA.SHA256 = map[string]string{"linux-amd64": strings.Repeat("cd", 32)}
	if err := VerifyManifestSignature(&tamperedSHA, pub); err == nil {
		t.Fatal("tampered sha256 must fail verification")
	}

	// 通过环境变量注入公钥时的端到端验证
	t.Setenv("RABBIT_UPDATE_PUBLIC_KEY", hex.EncodeToString(pub))
	svc := newManifestTestService()
	if err := svc.verifyManifestForUpdate(m); err != nil {
		t.Fatalf("verifyManifestForUpdate failed: %v", err)
	}
	mNoSig := *m
	mNoSig.Signature = ""
	if err := svc.verifyManifestForUpdate(&mNoSig); err == nil {
		t.Fatal("verifyManifestForUpdate must reject unsigned manifest when public key is configured")
	}
}

func TestFetchManifestForUpdateSkipsUntrustedMirrorWithoutKey(t *testing.T) {
	var primaryHits, mirrorHits atomic.Int32
	primary := newManifestServer(t, 0, &primaryHits, http.StatusOK)
	mirror := newManifestServer(t, 0, &mirrorHits, http.StatusOK)

	t.Setenv("RABBIT_UPDATE_MANIFEST_URL", primary.URL)
	t.Setenv("RABBIT_UPDATE_MANIFEST_FALLBACK_URL", primary.URL)
	t.Setenv("RABBIT_UPDATE_MANIFEST_MIRROR_URL", mirror.URL)
	t.Setenv("RABBIT_UPDATE_PUBLIC_KEY", "")

	svc := newManifestTestService()
	if _, err := svc.fetchManifestForUpdate(context.Background()); err != nil {
		t.Fatalf("fetchManifestForUpdate: %v", err)
	}
	if mirrorHits.Load() != 0 {
		t.Fatalf("untrusted mirror must not be queried for binary update without signature key, got %d hits", mirrorHits.Load())
	}

	// 配置公钥后允许竞速镜像（后续由验签保证完整性）
	pub, _, _ := ed25519.GenerateKey(rand.Reader)
	t.Setenv("RABBIT_UPDATE_PUBLIC_KEY", hex.EncodeToString(pub))
	failPrimary := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
	}))
	t.Cleanup(failPrimary.Close)
	t.Setenv("RABBIT_UPDATE_MANIFEST_URL", failPrimary.URL)
	t.Setenv("RABBIT_UPDATE_MANIFEST_FALLBACK_URL", failPrimary.URL)

	if _, err := svc.fetchManifestForUpdate(context.Background()); err != nil {
		t.Fatalf("fetchManifestForUpdate with key: %v", err)
	}
	if mirrorHits.Load() != 1 {
		t.Fatalf("expected mirror hit with key configured, got %d", mirrorHits.Load())
	}
}

func TestValidateAssetDownloadURL(t *testing.T) {
	valid := []string{
		"https://github.com/reisen7/rabbit-panel/releases/download/v2.3.7/rabbit-panel-linux-amd64-v2.3.7",
		"https://objects.githubusercontent.com/github-production-release-asset/123/rabbit-panel",
		"https://release-assets.githubusercontent.com/rabbit-panel-linux-arm64",
	}
	for _, u := range valid {
		if _, err := validateAssetDownloadURL(u); err != nil {
			t.Errorf("valid asset URL %q rejected: %v", u, err)
		}
	}

	invalid := []string{
		"http://github.com/reisen7/rabbit-panel/releases/download/v2.3.7/bin", // 非 HTTPS
		"https://evil.example.com/rabbit-panel",                               // 非白名单域名
		"https://user:pass@github.com/reisen7/rabbit-panel/bin",               // userinfo
		"https://github.com/reisen7/rabbit-panel/..",                          // 路径穿越文件名
		"file:///etc/passwd", // 非法协议
	}
	for _, u := range invalid {
		if _, err := validateAssetDownloadURL(u); err == nil {
			t.Errorf("invalid asset URL %q accepted", u)
		}
	}
}

func TestRenderBinaryApplyScriptHasNoUnquotedHeredocInjection(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("RABBIT_UPDATE_DIR", dir)
	svc := newManifestTestService()

	script := svc.renderBinaryApplyScript(
		"/usr/local/bin/rabbit-panel",
		filepath.Join(dir, "bin", "rabbit-panel-linux-amd64"),
		"rabbit-panel.service",
		"v2.4.0",
		strings.Repeat("a", 64),
	)

	if strings.Contains(script, "<<EOF") {
		t.Fatal("apply script must not use unquoted <<EOF heredoc")
	}
	if !strings.Contains(script, "sha256sum") {
		t.Fatal("apply script should verify sha256 before binary replacement")
	}
	if strings.Contains(script, "/tmp/rabbit-panel-update") {
		t.Fatal("apply script must not write to world-writable /tmp")
	}
}

func TestReconcileExternalResultIgnoresInjectedBinaryPath(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("RABBIT_UPDATE_DIR", dir)
	repo := &stubUpdateFileRepo{
		rec: &filerepo.UpdateSettingsRecord{
			PreparedBinaryPath: filepath.Join(dir, "bin", "legit"),
			PreparedVersion:    "v2.3.7",
			PreparedSHA256:     strings.Repeat("1", 64),
		},
	}
	svc := New(repo, BuildInfo{Version: "v2.3.6"}, "")

	// 即使结果文件中伪造了 prepared_binary_path 和 prepared_version，也不得被导入到 settings
	resultContent := "status=failed\nlast_error=boom\nclear_prepared=false\nprepared_binary_path=/tmp/evil-bin\nprepared_version=$(id)\n"
	if err := os.WriteFile(svc.updateResultPath(), []byte(resultContent), 0600); err != nil {
		t.Fatal(err)
	}
	if err := svc.reconcileExternalUpdateResult(); err != nil {
		t.Fatal(err)
	}
	if repo.rec.PreparedBinaryPath != filepath.Join(dir, "bin", "legit") {
		t.Fatalf("external result must not overwrite PreparedBinaryPath, got %q", repo.rec.PreparedBinaryPath)
	}
	if repo.rec.PreparedVersion != "v2.3.7" {
		t.Fatalf("external result must not overwrite PreparedVersion, got %q", repo.rec.PreparedVersion)
	}
}

func TestValidateUpdateVersionAndPathContainment(t *testing.T) {
	for _, good := range []string{"v2.3.7", "2.4.0-rc.1+build.2"} {
		if err := validateUpdateVersion(good); err != nil {
			t.Errorf("valid version %q rejected: %v", good, err)
		}
	}
	for _, bad := range []string{"", "$(id)", "v2.3.7\nwhoami", "v2.3.7;rm -rf /", "`id`"} {
		if err := validateUpdateVersion(bad); err == nil {
			t.Errorf("dangerous version %q accepted", bad)
		}
	}

	base := t.TempDir()
	if !isPathWithinDir(filepath.Join(base, "rabbit-panel"), base) {
		t.Fatal("child path should be inside base")
	}
	if isPathWithinDir(filepath.Join(base, "..", "evil"), base) {
		t.Fatal("parent traversal must be rejected")
	}
	if isPathWithinDir(base, base) {
		t.Fatal("base dir itself must not be treated as a binary file inside base")
	}
}

func TestManifestKey_EnvironmentOverridesBuildKey(t *testing.T) {
	buildKey, _, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	envKey, _, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	svc := New(nil, BuildInfo{}, hex.EncodeToString(buildKey))
	for _, tc := range []struct {
		name, override string
		want           ed25519.PublicKey
	}{
		{"build default", "", buildKey},
		{"environment override", hex.EncodeToString(envKey), envKey},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("RABBIT_UPDATE_PUBLIC_KEY", tc.override)
			got, configured, err := svc.resolveUpdatePublicKey()
			if err != nil || !configured || !got.Equal(tc.want) {
				t.Fatalf("unexpected manifest key, configured=%v err=%v", configured, err)
			}
		})
	}
}
