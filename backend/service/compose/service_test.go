package compose

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"sync"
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

func TestSaveProjectEnvFileEnforcesOptimisticLocking(t *testing.T) {
	t.Chdir(t.TempDir())
	repo := filerepo.New()
	if err := repo.EnsureComposeDir(); err != nil {
		t.Fatal(err)
	}
	if err := repo.CreateComposeProject("demo", "services: {}\n"); err != nil {
		t.Fatal(err)
	}
	svc := New(&countingDockerRepo{}, repo)

	content, exists, err := svc.GetProjectEnvFile("demo")
	if err != nil || content != "" || exists {
		t.Fatalf("initial env=%q exists=%v err=%v", content, exists, err)
	}

	initialTag := EnvFileETag("", false)
	if err := svc.SaveProjectEnvFile("demo", "", initialTag); err != nil {
		t.Fatalf("initial empty creation with EnvFileETag(\"\", false) failed: %v", err)
	}
	// Missing and existing-empty .env revisions must differ so concurrent creation fails.
	if err := svc.SaveProjectEnvFile("demo", "stale\n", initialTag); !errors.Is(err, ErrFileChanged) {
		t.Fatalf("reusing missing revision after empty create err=%v, want ErrFileChanged", err)
	}
	emptyTag := EnvFileETag("", true)
	if err := svc.SaveProjectEnvFile("demo", "A=1\n", emptyTag); err != nil {
		t.Fatalf("update from empty existing .env failed: %v", err)
	}
	content, exists, err = svc.GetProjectEnvFile("demo")
	if err != nil || !exists || content != "A=1\n" {
		t.Fatalf("after create env=%q exists=%v err=%v", content, exists, err)
	}

	// Reusing the initial revision after creation must be rejected.
	if err := svc.SaveProjectEnvFile("demo", "stale\n", initialTag); !errors.Is(err, ErrFileChanged) {
		t.Fatalf("stale initial revision err=%v, want ErrFileChanged", err)
	}
	for _, bad := range []string{"W/", "   ", `W/"bad"`} {
		if err := svc.SaveProjectEnvFile("demo", "bad\n", bad); !errors.Is(err, ErrFileChanged) {
			t.Fatalf("malformed validator %q err=%v, want ErrFileChanged", bad, err)
		}
	}
	if content, _, _ := svc.GetProjectEnvFile("demo"); content != "A=1\n" {
		t.Fatalf("stale writes changed env to %q", content)
	}

	tag := FileETag("A=1\n")
	if err := svc.SaveProjectEnvFile("demo", "B=2\n", tag); err != nil {
		t.Fatalf("valid update failed: %v", err)
	}
	if content, _, _ := svc.GetProjectEnvFile("demo"); content != "B=2\n" {
		t.Fatalf("updated env=%q", content)
	}

	// Concurrent saves sharing one revision: exactly one wins.
	const workers = 8
	sharedTag := FileETag("B=2\n")
	start := make(chan struct{})
	results := make(chan error, workers)
	var wg sync.WaitGroup
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			<-start
			results <- svc.SaveProjectEnvFile("demo", "C="+string(rune('a'+i))+"\n", sharedTag)
		}(i)
	}
	close(start)
	wg.Wait()
	close(results)
	success, changed := 0, 0
	for err := range results {
		switch {
		case err == nil:
			success++
		case errors.Is(err, ErrFileChanged):
			changed++
		default:
			t.Fatalf("unexpected concurrent env save error: %v", err)
		}
	}
	if success != 1 || changed != workers-1 {
		t.Fatalf("success=%d changed=%d, want 1/%d", success, changed, workers-1)
	}

	if err := svc.SaveProjectEnvFile("missing", "X=1\n", FileETag("")); err == nil {
		t.Fatal("expected saving env for missing project to fail")
	}
}

func TestBuildComposeProjectDeduplicatesDualStackPortsAndPreservesOrder(t *testing.T) {
	project := buildComposeProject("demo", []types.Container{{
		ID:    "111111111111",
		State: "running",
		Names: []string{"/demo-web-1"},
		Labels: map[string]string{
			"com.docker.compose.project": "demo",
			"com.docker.compose.service": "web",
		},
		Ports: []types.Port{
			{IP: "0.0.0.0", PublicPort: 443, PrivatePort: 443, Type: "tcp"},
			{IP: "::", PublicPort: 443, PrivatePort: 443, Type: "tcp"},
			{IP: "0.0.0.0", PublicPort: 80, PrivatePort: 8080, Type: "tcp"},
			{IP: "::", PublicPort: 80, PrivatePort: 8080, Type: "tcp"},
			{IP: "0.0.0.0", PublicPort: 53, PrivatePort: 53, Type: "udp"},
		},
	}})

	if project.Status != "running" {
		t.Fatalf("status = %q; want running", project.Status)
	}
	if len(project.Containers) != 1 {
		t.Fatalf("containers = %+v; want 1 container", project.Containers)
	}
	want := "443:443, 80:8080, 53:53"
	if project.Containers[0].Ports != want {
		t.Fatalf("ports = %q; want %q", project.Containers[0].Ports, want)
	}
}

func TestBuildComposeProjectLeavesPortsEmptyWithoutPublicPorts(t *testing.T) {
	project := buildComposeProject("demo", []types.Container{{
		ID:    "222222222222",
		State: "exited",
		Names: []string{"/demo-web-1"},
		Labels: map[string]string{
			"com.docker.compose.project": "demo",
			"com.docker.compose.service": "web",
		},
		Ports: []types.Port{
			{IP: "0.0.0.0", PrivatePort: 80, Type: "tcp"},
			{IP: "::", PrivatePort: 443, Type: "tcp"},
		},
	}})

	if project.Status != "stopped" {
		t.Fatalf("status = %q; want stopped", project.Status)
	}
	if project.Containers[0].Ports != "" {
		t.Fatalf("ports = %q; want empty", project.Containers[0].Ports)
	}
}
