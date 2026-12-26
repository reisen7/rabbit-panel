package file

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
)

func TestValidateComposeProjectName(t *testing.T) {
	valid := []string{"myproject", "my-project", "my_project", "proj.ect", "Proj123"}
	for _, name := range valid {
		if err := ValidateComposeProjectName(name); err != nil {
			t.Errorf("expected %q to be valid, got %v", name, err)
		}
	}

	invalid := []string{
		"", " ", ".", "..",
		"../etc", `..\etc`, "foo/../bar", "foo/bar", `foo\bar`,
		"/etc", "my..project", " leading", "trailing ",
	}
	for _, name := range invalid {
		if err := ValidateComposeProjectName(name); err == nil {
			t.Errorf("expected %q to be invalid, got nil", name)
		}
	}
}

func TestComposeProjectPathTraversalBlocked(t *testing.T) {
	repo := New()
	base := t.TempDir()
	repo.composeBaseDir = filepath.Join(base, "compose_projects")

	// 在基目录外放一个诱饵目录，穿越成功时它会被删掉
	decoy := filepath.Join(base, "decoy")
	if err := os.MkdirAll(decoy, 0755); err != nil {
		t.Fatal(err)
	}

	if err := repo.DeleteComposeProject("../decoy"); err == nil {
		t.Fatal("expected traversal delete to be rejected")
	}
	if _, err := os.Stat(decoy); err != nil {
		t.Fatal("decoy directory must survive traversal attempt")
	}

	if _, err := repo.GetComposeFile("../../etc/passwd"); err == nil {
		t.Fatal("expected traversal read to be rejected")
	}
	if err := repo.SaveComposeFile("../evil", "x"); err == nil {
		t.Fatal("expected traversal write to be rejected")
	}
	if err := repo.CreateComposeProject("../evil", "x"); err == nil {
		t.Fatal("expected traversal create to be rejected")
	}
	if repo.ComposeProjectExists("../compose_projects") {
		t.Fatal("expected traversal exists-check to be false")
	}
}

func TestSaveComposeFileResolvesExistingNamesAndDefaults(t *testing.T) {
	repo := New()
	repo.composeBaseDir = t.TempDir()
	for _, name := range []string{"docker-compose.yaml", "compose.yml", "compose.yaml", "docker-compose.yml"} {
		t.Run(name, func(t *testing.T) {
			project := name + "-project"
			dir := repo.GetComposeProjectDir(project)
			if err := os.MkdirAll(dir, 0755); err != nil {
				t.Fatal(err)
			}
			target := filepath.Join(dir, name)
			if err := os.WriteFile(target, []byte("old"), 0600); err != nil {
				t.Fatal(err)
			}
			if err := repo.CreateComposeProject(project, "ignored"); err != nil {
				t.Fatal(err)
			}
			if got, err := repo.GetComposeFile(project); err != nil || got != "old" {
				t.Fatalf("read=%q %v", got, err)
			}
			if err := repo.SaveComposeFile(project, "new"); err != nil {
				t.Fatal(err)
			}
			if data, err := os.ReadFile(target); err != nil || string(data) != "new" {
				t.Fatalf("original path=%q %v", data, err)
			}
			entries, _ := os.ReadDir(dir)
			if len(entries) != 1 || entries[0].Name() != name {
				t.Fatalf("unexpected files: %v", entries)
			}
		})
	}
	if err := repo.CreateComposeProject("fresh", "new"); err != nil {
		t.Fatal(err)
	}
	if data, err := os.ReadFile(filepath.Join(repo.GetComposeProjectDir("fresh"), "docker-compose.yml")); err != nil || string(data) != "new" {
		t.Fatalf("default=%q %v", data, err)
	}
}

func newExclusiveTestStore(t *testing.T) *Store {
	t.Helper()
	return &Store{composeBaseDir: filepath.Join(t.TempDir(), "compose_projects")}
}

const composeFileNamesAll = "docker-compose.yml,docker-compose.yaml,compose.yml,compose.yaml"

func TestCreateProjectExclusiveCreatesProjectWithContent(t *testing.T) {
	repo := newExclusiveTestStore(t)
	const content = "services:\n  web:\n    image: nginx\n"

	if err := repo.CreateProjectExclusive("demo", content); err != nil {
		t.Fatalf("CreateProjectExclusive: %v", err)
	}
	dir := repo.GetComposeProjectDir("demo")
	filePath := filepath.Join(dir, "docker-compose.yml")
	data, err := os.ReadFile(filePath)
	if err != nil || string(data) != content {
		t.Fatalf("docker-compose.yml=%q err=%v", data, err)
	}
	info, err := os.Stat(filePath)
	if err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS != "windows" {
		if perm := info.Mode().Perm(); perm != 0600 {
			t.Fatalf("file perm=%o, want 600", perm)
		}
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 || entries[0].Name() != "docker-compose.yml" {
		t.Fatalf("unexpected project entries: %v", entries)
	}
	if got, err := repo.GetComposeFile("demo"); err != nil || got != content {
		t.Fatalf("GetComposeFile=%q err=%v", got, err)
	}
}

func TestCreateProjectExclusiveRejectsExistingDirectoryWithoutOverwrite(t *testing.T) {
	fileNames := strings.Split(composeFileNamesAll, ",")
	for _, fileName := range fileNames {
		t.Run(fileName, func(t *testing.T) {
			repo := newExclusiveTestStore(t)
			dir := repo.GetComposeProjectDir("existing")
			if err := os.MkdirAll(dir, 0755); err != nil {
				t.Fatal(err)
			}
			target := filepath.Join(dir, fileName)
			if err := os.WriteFile(target, []byte("old-"+fileName), 0644); err != nil {
				t.Fatal(err)
			}

			err := repo.CreateProjectExclusive("existing", "new-content")
			if !errors.Is(err, ErrProjectExists) {
				t.Fatalf("err=%v, want ErrProjectExists", err)
			}
			data, readErr := os.ReadFile(target)
			if readErr != nil || string(data) != "old-"+fileName {
				t.Fatalf("existing %s overwritten: %q err=%v", fileName, data, readErr)
			}
			entries, readDirErr := os.ReadDir(dir)
			if readDirErr != nil {
				t.Fatal(readDirErr)
			}
			if len(entries) != 1 || entries[0].Name() != fileName {
				t.Fatalf("unexpected files after rejected create: %v", entries)
			}
		})
	}

	t.Run("empty existing directory", func(t *testing.T) {
		repo := newExclusiveTestStore(t)
		dir := repo.GetComposeProjectDir("existing")
		if err := os.MkdirAll(dir, 0755); err != nil {
			t.Fatal(err)
		}
		if err := repo.CreateProjectExclusive("existing", "new-content"); !errors.Is(err, ErrProjectExists) {
			t.Fatalf("err=%v, want ErrProjectExists", err)
		}
		entries, err := os.ReadDir(dir)
		if err != nil {
			t.Fatal(err)
		}
		if len(entries) != 0 {
			t.Fatalf("empty existing directory gained files: %v", entries)
		}
	})
}

func TestCreateProjectExclusiveRejectsInvalidNameWithoutCreatingBase(t *testing.T) {
	repo := newExclusiveTestStore(t)
	if err := repo.CreateProjectExclusive("../evil", "x"); err == nil {
		t.Fatal("expected invalid name to be rejected")
	}
	if _, err := os.Stat(repo.composeBaseDir); !os.IsNotExist(err) {
		t.Fatalf("invalid name created base dir: %v", err)
	}
}

func TestCreateProjectExclusiveConcurrentCallsCreateExactlyOnce(t *testing.T) {
	repo := newExclusiveTestStore(t)
	const workers = 16

	start := make(chan struct{})
	errCh := make(chan error, workers)
	var wg sync.WaitGroup
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			<-start
			errCh <- repo.CreateProjectExclusive("race", fmt.Sprintf("content-%d\n", i))
		}(i)
	}
	close(start)
	wg.Wait()
	close(errCh)

	success, exists := 0, 0
	for err := range errCh {
		switch {
		case err == nil:
			success++
		case errors.Is(err, ErrProjectExists):
			exists++
		default:
			t.Fatalf("unexpected concurrent error: %v", err)
		}
	}
	if success != 1 || exists != workers-1 {
		t.Fatalf("success=%d exists=%d, want 1/%d", success, exists, workers-1)
	}
	content, err := repo.GetComposeFile("race")
	if err != nil || !strings.HasPrefix(content, "content-") {
		t.Fatalf("winner content=%q err=%v", content, err)
	}
	entries, err := os.ReadDir(repo.GetComposeProjectDir("race"))
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 || entries[0].Name() != "docker-compose.yml" {
		t.Fatalf("unexpected concurrent entries: %v", entries)
	}
}

func TestCreateProjectExclusiveWriteFailureCleansCreatedArtifacts(t *testing.T) {
	original := writeNewComposeFile
	t.Cleanup(func() { writeNewComposeFile = original })
	writeErr := errors.New("disk full")
	writeNewComposeFile = func(filePath, content string) error {
		if err := os.WriteFile(filePath, []byte("partial"), 0600); err != nil {
			return err
		}
		return writeErr
	}

	repo := newExclusiveTestStore(t)
	err := repo.CreateProjectExclusive("broken", "content")
	if !errors.Is(err, writeErr) {
		t.Fatalf("err=%v, want wrapped write failure", err)
	}
	if _, statErr := os.Stat(repo.GetComposeProjectDir("broken")); !os.IsNotExist(statErr) {
		t.Fatalf("created directory not cleaned up: %v", statErr)
	}
	if _, statErr := os.Stat(filepath.Join(repo.GetComposeProjectDir("broken"), "docker-compose.yml")); !os.IsNotExist(statErr) {
		t.Fatalf("partial compose file survived cleanup: %v", statErr)
	}
}

func TestCreateProjectExclusiveWriteFailureNeverRemovesForeignContent(t *testing.T) {
	original := writeNewComposeFile
	t.Cleanup(func() { writeNewComposeFile = original })
	writeErr := errors.New("disk full")
	writeNewComposeFile = func(filePath, content string) error {
		if err := os.WriteFile(filePath, []byte("partial"), 0600); err != nil {
			return err
		}
		dir := filepath.Dir(filePath)
		if err := os.WriteFile(filepath.Join(dir, "keep.txt"), []byte("foreign"), 0644); err != nil {
			return err
		}
		return writeErr
	}

	repo := newExclusiveTestStore(t)
	err := repo.CreateProjectExclusive("partial-failure", "content")
	if !errors.Is(err, writeErr) {
		t.Fatalf("err=%v, want wrapped write failure", err)
	}
	dir := repo.GetComposeProjectDir("partial-failure")
	if data, readErr := os.ReadFile(filepath.Join(dir, "keep.txt")); readErr != nil || string(data) != "foreign" {
		t.Fatalf("foreign content removed: %q err=%v", data, readErr)
	}
	if _, statErr := os.Stat(filepath.Join(dir, "docker-compose.yml")); !os.IsNotExist(statErr) {
		t.Fatalf("partial compose file survived cleanup: %v", statErr)
	}
}

func TestComposeEnvFileMissingReturnsNotExists(t *testing.T) {
	repo := newExclusiveTestStore(t)
	if err := os.MkdirAll(repo.GetComposeProjectDir("demo"), 0755); err != nil {
		t.Fatal(err)
	}

	content, exists, err := repo.GetComposeEnvFile("demo")
	if err != nil || content != "" || exists {
		t.Fatalf("GetComposeEnvFile=%q exists=%v err=%v, want empty/false/nil", content, exists, err)
	}
}

func TestSaveComposeEnvFileCreatesPrivateFileAndRoundTrips(t *testing.T) {
	repo := newExclusiveTestStore(t)
	if err := repo.CreateComposeProject("demo", "services: {}\n"); err != nil {
		t.Fatal(err)
	}

	const envContent = "SECRET_TOKEN=topsecret\nDB_PASSWORD=p@ss\n"
	if err := repo.SaveComposeEnvFile("demo", envContent); err != nil {
		t.Fatalf("SaveComposeEnvFile: %v", err)
	}

	envPath := filepath.Join(repo.GetComposeProjectDir("demo"), ".env")
	info, err := os.Stat(envPath)
	if err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS != "windows" && info.Mode().Perm() != 0600 {
		t.Fatalf("env perm=%o, want 600", info.Mode().Perm())
	}
	entries, err := os.ReadDir(repo.GetComposeProjectDir("demo"))
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range entries {
		if strings.Contains(entry.Name(), ".tmp-") {
			t.Fatalf("leftover temp file: %s", entry.Name())
		}
	}

	content, exists, err := repo.GetComposeEnvFile("demo")
	if err != nil || !exists || content != envContent {
		t.Fatalf("GetComposeEnvFile=%q exists=%v err=%v", content, exists, err)
	}
}

func TestComposeEnvFileRejectsSymlink(t *testing.T) {
	repo := newExclusiveTestStore(t)
	dir := repo.GetComposeProjectDir("demo")
	if err := os.MkdirAll(dir, 0755); err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(t.TempDir(), "outside.env")
	if err := os.WriteFile(target, []byte("OUTSIDE=1\n"), 0600); err != nil {
		t.Fatal(err)
	}
	envPath := filepath.Join(dir, ".env")
	if err := os.Symlink(target, envPath); err != nil {
		t.Skipf("symlink not supported in this environment: %v", err)
	}

	if _, _, err := repo.GetComposeEnvFile("demo"); err == nil {
		t.Fatal("expected symlink .env read to be rejected")
	}
	if err := repo.SaveComposeEnvFile("demo", "OVERWRITE=1\n"); err == nil {
		t.Fatal("expected symlink .env save to be rejected")
	}
	data, err := os.ReadFile(target)
	if err != nil || string(data) != "OUTSIDE=1\n" {
		t.Fatalf("symlink target modified: %q err=%v", data, err)
	}
}

func TestComposeEnvFileRejectsInvalidProjectName(t *testing.T) {
	repo := newExclusiveTestStore(t)
	for _, name := range []string{"../evil", "foo/bar", "", ".."} {
		if _, _, err := repo.GetComposeEnvFile(name); err == nil {
			t.Fatalf("GetComposeEnvFile(%q) succeeded, want error", name)
		}
		if err := repo.SaveComposeEnvFile(name, "A=1\n"); err == nil {
			t.Fatalf("SaveComposeEnvFile(%q) succeeded, want error", name)
		}
	}
}

func TestSaveComposeEnvFileMissingProjectFails(t *testing.T) {
	repo := newExclusiveTestStore(t)
	if err := os.MkdirAll(repo.composeBaseDir, 0755); err != nil {
		t.Fatal(err)
	}
	if err := repo.SaveComposeEnvFile("ghost", "A=1\n"); err == nil {
		t.Fatal("expected save to missing project directory to fail")
	}
	if _, err := os.Stat(repo.GetComposeProjectDir("ghost")); !os.IsNotExist(err) {
		t.Fatalf("save created orphan project directory: %v", err)
	}
}
