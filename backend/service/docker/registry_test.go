package docker

import (
	"bytes"
	"encoding/json"
	"log"
	"os"
	"path/filepath"
	"runtime"
	"testing"

	filerepo "rabbit-panel/repository/file"
)

func TestImageRegistryHost(t *testing.T) {
	cases := map[string]string{
		"nginx":                         "docker.io",
		"nginx:latest":                  "docker.io",
		"library/nginx":                 "docker.io",
		"user/app:1":                    "docker.io",
		"ghcr.io/org/app:latest":        "ghcr.io",
		"registry.example.com:5000/app": "registry.example.com:5000",
		"localhost:5000/app":            "localhost:5000",
	}
	for image, host := range cases {
		if got := imageRegistryHost(image); got != host {
			t.Fatalf("%s: got %s, want %s", image, got, host)
		}
	}
}

func TestSplitRegistryURL(t *testing.T) {
	host, bases := splitRegistryURL("https://GHCR.io/v2/")
	if host != "ghcr.io" {
		t.Fatalf("host %s", host)
	}
	if len(bases) != 2 || bases[0] != "https://ghcr.io" {
		t.Fatalf("bases %#v", bases)
	}

	host, bases = splitRegistryURL("http://127.0.0.1:5000")
	if host != "127.0.0.1:5000" || bases[0] != "http://127.0.0.1:5000" {
		t.Fatalf("http host %s bases %#v", host, bases)
	}
}

func TestHostsMatchDockerHub(t *testing.T) {
	if !hostsMatch("docker.io", "index.docker.io") {
		t.Fatal("docker hub aliases should match")
	}
	if hostsMatch("ghcr.io", "docker.io") {
		t.Fatal("different registries should not match")
	}
}

func TestCLISyncFailurePreservesConfigAndCommittedPanelChanges(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir)
	t.Setenv("DOCKER_CONFIG", dir)
	path := dockerCLIConfigPath()
	svc := NewRegistryService(filerepo.New())
	for _, raw := range []string{"", "{corrupt", "[]", "null", `{"auths":[]}`, `{"auths":null}`} {
		if err := os.WriteFile(path, []byte(raw), 0600); err != nil {
			t.Fatal(err)
		}
		if err := svc.syncDockerCLIAuth(nil); err == nil {
			t.Fatalf("accepted invalid CLI config %q", raw)
		}
		if got, err := os.ReadFile(path); err != nil || string(got) != raw {
			t.Fatalf("CLI config changed: %q, %v", got, err)
		}
	}
	var warnings bytes.Buffer
	previous := log.Writer()
	log.SetOutput(&warnings)
	defer log.SetOutput(previous)
	rec := &filerepo.RegistryRecord{URL: "registry.example", Username: "demo", Password: "secret"}
	if err := svc.CreateRegistry(rec); err != nil {
		t.Fatal(err)
	}
	if saved, err := filerepo.New().LoadRegistries(); err != nil || saved[rec.URL] == nil || saved[rec.URL].Password != rec.Password {
		t.Fatalf("panel record not saved: %v", err)
	}
	if err := svc.DeleteRegistry(rec.URL); err != nil {
		t.Fatal(err)
	}
	if bytes.Count(warnings.Bytes(), []byte("同步 Docker CLI 凭据失败")) != 2 || bytes.Contains(warnings.Bytes(), []byte(rec.Password)) {
		t.Fatalf("expected two CLI sync warnings without credentials: %s", &warnings)
	}
	if saved, err := filerepo.New().LoadRegistries(); err != nil || len(saved) != 0 {
		t.Fatalf("panel record not deleted: %v", err)
	}
	if got, err := os.ReadFile(path); err != nil || string(got) != `{"auths":null}` {
		t.Fatalf("CLI config changed after panel updates: %q, %v", got, err)
	}
}

func TestDockerCLIAuthReplacesFileAtomicallyAndKeepsUnmanagedFields(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("DOCKER_CONFIG", dir)
	path := dockerCLIConfigPath()
	initial := `{"credsStore":"desktop","auths":{"other":{"auth":"other"}}}`
	if err := os.WriteFile(path, []byte(initial), 0644); err != nil {
		t.Fatal(err)
	}
	old := filepath.Join(dir, "old")
	if err := os.Link(path, old); err != nil {
		t.Fatal(err)
	}
	svc := NewRegistryService(nil)
	if err := svc.syncDockerCLIAuth(map[string]*filerepo.RegistryRecord{
		"registry.example": {URL: "registry.example", Username: "demo", Password: "secret"},
	}); err != nil {
		t.Fatal(err)
	}
	if got, err := os.ReadFile(old); err != nil || string(got) != initial {
		t.Fatalf("old inode modified: %q, %v", got, err)
	}
	if info, err := os.Stat(path); err != nil || runtime.GOOS != "windows" && info.Mode().Perm() != 0600 {
		t.Fatalf("insecure CLI file: %v, %v", info, err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var cfg struct {
		CredsStore string
		Auths      map[string]struct{ Auth string }
	}
	if err := json.Unmarshal(data, &cfg); err != nil || cfg.CredsStore != "desktop" || cfg.Auths["other"].Auth != "other" || cfg.Auths["registry.example"].Auth != "ZGVtbzpzZWNyZXQ=" {
		t.Fatalf("incorrect CLI config: %s, %v", data, err)
	}
}
