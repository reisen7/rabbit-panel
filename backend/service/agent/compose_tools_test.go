package agent

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestComposeToolsUseResolvedProjectFile(t *testing.T) {
	projectDir := t.TempDir()
	for _, filename := range []string{"docker-compose.yaml", "compose.yml", "compose.yaml"} {
		if err := os.WriteFile(filepath.Join(projectDir, filename), nil, 0600); err != nil {
			t.Fatal(err)
		}
	}
	// The repository resolver prefers docker-compose.yaml over either compose.* file.
	for _, tc := range []struct {
		tool string
		args []string
	}{
		{"list_compose_projects", []string{"ps", "--format", "json"}},
		{"compose_up", []string{"up", "-d"}},
		{"compose_down", []string{"down"}},
		{"compose_restart", []string{"restart"}},
		{"compose_status", []string{"ps", "--format", "table {{.Name}}\t{{.Status}}"}},
	} {
		t.Run(tc.tool, func(t *testing.T) {
			cmd, err := newComposeToolCommand(t.Context(), projectDir, tc.tool)
			want := append([]string{"docker", "compose", "-f", "docker-compose.yaml"}, tc.args...)
			if err != nil {
				t.Fatal(err)
			}
			if cmd.Dir != projectDir || !slices.Equal(cmd.Args, want) {
				t.Fatalf("command args=%q dir=%q, want %q in %q", cmd.Args, cmd.Dir, want, projectDir)
			}
		})
	}
}

func TestComposeToolsReportInvalidComposeFile(t *testing.T) {
	t.Chdir(t.TempDir())
	if err := os.MkdirAll(filepath.Join("compose_projects", "broken", "compose.yaml"), 0700); err != nil {
		t.Fatal(err)
	}
	s := &Service{}
	if got := s.executeLocalTool(t.Context(), "list_compose_projects", nil); !strings.Contains(got, "| broken | unknown |") {
		t.Fatalf("list output = %q", got)
	}
	for _, name := range []string{"compose_up", "compose_down", "compose_restart", "compose_status"} {
		if got := s.executeLocalTool(t.Context(), name, []string{"broken"}); !strings.Contains(got, "解析 Compose 文件") {
			t.Errorf("%s output = %q", name, got)
		}
	}
}
