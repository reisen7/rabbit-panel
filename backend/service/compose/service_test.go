package compose

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"

	"github.com/docker/docker/api/types"

	dockerrepo "rabbit-panel/repository/docker"
	filerepo "rabbit-panel/repository/file"
)

type countingDockerRepo struct {
	dockerrepo.Repository
	listCalls  atomic.Int32
	containers []types.Container
}

func (m *countingDockerRepo) ContainerList(context.Context, types.ContainerListOptions) ([]types.Container, error) {
	m.listCalls.Add(1)
	return m.containers, nil
}

func TestComposeListProjectsSingleContainerList(t *testing.T) {
	t.Chdir(t.TempDir())
	fileRepo := filerepo.New()
	if err := fileRepo.EnsureComposeDir(); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"app-a", "app-b", "app-c", "app-d"} {
		if err := fileRepo.CreateComposeProject(name, "services:\n  web:\n    image: nginx\n"); err != nil {
			t.Fatal(err)
		}
	}

	dockerRepo := &countingDockerRepo{
		containers: []types.Container{
			{ID: "111111111111", State: "running", Labels: map[string]string{"com.docker.compose.project": "app-a", "com.docker.compose.service": "web"}},
			{ID: "222222222222", State: "running", Labels: map[string]string{"com.docker.compose.project": "app-b", "com.docker.compose.service": "web"}},
			{ID: "333333333333", State: "exited", Labels: map[string]string{"com.docker.compose.project": "app-b", "com.docker.compose.service": "db"}},
			{ID: "444444444444", State: "exited", Labels: map[string]string{"com.docker.compose.project": "app-c", "com.docker.compose.service": "web"}},
		},
	}

	svc := New(dockerRepo, fileRepo)
	projects, err := svc.ListProjectsWithContext(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if calls := dockerRepo.listCalls.Load(); calls != 1 {
		t.Fatalf("expected 1 ContainerList call for 4 projects, got %d", calls)
	}

	statusByName := make(map[string]string, len(projects))
	for _, p := range projects {
		statusByName[p.Name] = p.Status
	}
	if statusByName["app-a"] != "running" || statusByName["app-b"] != "partial" || statusByName["app-c"] != "stopped" || statusByName["app-d"] != "stopped" {
		t.Fatalf("unexpected compose statuses: %+v", statusByName)
	}
}

func TestSaveProjectFileAcceptsWeakETagValidators(t *testing.T) {
	t.Chdir(t.TempDir())
	repo := filerepo.New()
	if err := repo.EnsureComposeDir(); err != nil {
		t.Fatal(err)
	}
	content := "services: {}\n"
	if err := repo.CreateComposeProject("demo", content); err != nil {
		t.Fatal(err)
	}
	svc := New(&countingDockerRepo{}, repo)
	for _, weak := range []string{"W/", "w/"} {
		next := content + "# edited\n"
		if err := svc.SaveProjectFile("demo", next, weak+FileETag(content)); err != nil {
			t.Fatalf("weak prefix %q rejected: %v", weak, err)
		}
		content = next
	}
	if err := svc.SaveProjectFile("demo", "spaced", "  W/ "+FileETag(content)+"  "); err != nil {
		t.Fatalf("padded weak validator rejected: %v", err)
	}
	got, err := svc.GetProjectFile("demo")
	if err != nil || got != "spaced" {
		t.Fatalf("file=%q err=%v", got, err)
	}
}

func TestSaveProjectFileRejectsMalformedETagValidators(t *testing.T) {
	t.Chdir(t.TempDir())
	repo := filerepo.New()
	if err := repo.EnsureComposeDir(); err != nil {
		t.Fatal(err)
	}
	const content = "services: {}\n"
	if err := repo.CreateComposeProject("demo", content); err != nil {
		t.Fatal(err)
	}
	svc := New(&countingDockerRepo{}, repo)
	for _, tag := range []string{"W/", "w/", "   ", `W/"bad"`, `w/"bad"`, `W/"` + FileETag(content) + `" extra`} {
		if err := svc.SaveProjectFile("demo", "overwrite", tag); !errors.Is(err, ErrFileChanged) {
			t.Fatalf("malformed validator %q: err=%v", tag, err)
		}
	}
	got, err := svc.GetProjectFile("demo")
	if err != nil || got != content {
		t.Fatalf("file changed: %q err=%v", got, err)
	}
}

func TestComposeRevisionUpdatesOriginalYamlFile(t *testing.T) {
	t.Chdir(t.TempDir())
	repo := filerepo.New()
	dir := repo.GetComposeProjectDir("project")
	if err := os.MkdirAll(dir, 0755); err != nil {
		t.Fatal(err)
	}
	yaml := filepath.Join(dir, "docker-compose.yaml")
	const old = "name: actual-project\nservices: {}\n"
	const next = "name: updated-project\nservices: {}\n"
	if err := os.WriteFile(yaml, []byte(old), 0644); err != nil {
		t.Fatal(err)
	}
	svc := New(&countingDockerRepo{}, repo)
	if got, err := svc.GetProjectFile("project"); err != nil || got != old {
		t.Fatalf("file=%s %v", got, err)
	}
	if err := svc.SaveProjectFile("project", next, FileETag(old)); err != nil {
		t.Fatal(err)
	}
	if got, err := os.ReadFile(yaml); err != nil || string(got) != next {
		t.Fatalf("yaml=%s %v", got, err)
	}
	if _, err := os.Stat(filepath.Join(dir, "docker-compose.yml")); !os.IsNotExist(err) {
		t.Fatalf("extra yml exists: %v", err)
	}
	if name := effectiveComposeName(dir); name != "updated-project" {
		t.Fatalf("effective compose name=%s", name)
	}
}

func TestCreateProjectExclusiveThroughServiceCreatesOnceAndPreservesExistingContent(t *testing.T) {
	t.Chdir(t.TempDir())
	repo := filerepo.New()
	if err := repo.EnsureComposeDir(); err != nil {
		t.Fatal(err)
	}
	svc := New(&countingDockerRepo{}, repo)

	if ErrProjectExists != filerepo.ErrProjectExists {
		t.Fatal("compose ErrProjectExists must mirror the repository sentinel")
	}

	if err := svc.CreateProject("legacy", "old"); err != nil {
		t.Fatalf("legacy CreateProject: %v", err)
	}
	if err := svc.CreateProject("legacy", "ignored"); err != nil {
		t.Fatalf("legacy idempotent CreateProject: %v", err)
	}
	if got, err := svc.GetProjectFile("legacy"); err != nil || got != "old" {
		t.Fatalf("legacy CreateProject changed content: %q err=%v", got, err)
	}
	if err := svc.CreateProjectExclusive("legacy", "new"); !errors.Is(err, ErrProjectExists) {
		t.Fatalf("exclusive on existing err=%v, want ErrProjectExists", err)
	}
	if got, err := svc.GetProjectFile("legacy"); err != nil || got != "old" {
		t.Fatalf("exclusive overwrote existing content: %q err=%v", got, err)
	}

	if err := svc.CreateProjectExclusive("fresh", "fresh-content"); err != nil {
		t.Fatalf("exclusive create: %v", err)
	}
	if got, err := svc.GetProjectFile("fresh"); err != nil || got != "fresh-content" {
		t.Fatalf("exclusive content=%q err=%v", got, err)
	}
	if err := svc.CreateProjectExclusive("fresh", "second-content"); !errors.Is(err, ErrProjectExists) {
		t.Fatalf("second exclusive err=%v, want ErrProjectExists", err)
	}
	if got, err := svc.GetProjectFile("fresh"); err != nil || got != "fresh-content" {
		t.Fatalf("second exclusive overwrote content: %q err=%v", got, err)
	}
}
