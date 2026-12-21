package container

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/docker/docker/api/types"
	"github.com/docker/docker/pkg/stdcopy"
	"github.com/gin-gonic/gin"

	"rabbit-panel/config"
	dockerrepo "rabbit-panel/repository/docker"
)

type fileReadDocker struct {
	dockerrepo.Repository
	t          *testing.T
	stream     *bytes.Buffer
	running    bool
	exitCode   int
	inspectErr error
}

func (d *fileReadDocker) ContainerExecCreate(_ context.Context, id string, cfg types.ExecConfig) (types.IDResponse, error) {
	wantCmd := []string{"head", "-c", "1048577", "--", "-file.txt"}
	if id != "c1" || !cfg.AttachStdout || !cfg.AttachStderr || !slices.Equal(cfg.Cmd, wantCmd) {
		d.t.Fatalf("unexpected exec for %q: %+v", id, cfg)
	}
	return types.IDResponse{ID: "read-exec"}, nil
}

func (d *fileReadDocker) ContainerExecAttach(_ context.Context, id string, _ types.ExecStartCheck) (types.HijackedResponse, error) {
	if id != "read-exec" {
		d.t.Fatalf("unexpected exec attach ID: %q", id)
	}
	conn, peer := net.Pipe()
	d.t.Cleanup(func() { peer.Close() })
	return types.HijackedResponse{Conn: conn, Reader: bufio.NewReader(d.stream)}, nil
}

func (d *fileReadDocker) ContainerExecInspect(_ context.Context, id string) (types.ContainerExecInspect, error) {
	if id != "read-exec" || d.stream.Len() != 0 {
		d.t.Fatalf("exec inspected before draining the attached stream or with wrong ID: %q", id)
	}
	return types.ContainerExecInspect{Running: d.running, ExitCode: d.exitCode}, d.inspectErr
}

func TestHandleContainerFileRead(t *testing.T) {
	gin.SetMode(gin.TestMode)
	const limit = 1048576
	for _, tc := range []struct {
		name       string
		size       int
		suffix     string
		stderr     string
		running    bool
		exitCode   int
		inspectErr error
		wantStatus int
		wantError  string
		wantBinary bool
	}{
		{name: "empty file is complete", wantStatus: http.StatusOK},
		{name: "small file is returned in full", size: 25, wantStatus: http.StatusOK},
		{name: "valid UTF-8 is returned in full", suffix: "测试", wantStatus: http.StatusOK},
		{name: "invalid UTF-8 is binary", suffix: "\xff", wantStatus: http.StatusOK, wantBinary: true},
		{name: "text containing NUL is binary", suffix: "prefix\x00tail", wantStatus: http.StatusOK, wantBinary: true},
		{name: "file exactly at limit is complete", size: limit, wantStatus: http.StatusOK},
		{name: "file over limit is capped and marked truncated", size: limit + 1, wantStatus: http.StatusOK},
		{name: "running exec does not return partial stdout", running: true, size: 25, wantStatus: http.StatusBadGateway, wantError: "file read did not finish"},
		{name: "running exec takes precedence over exit code", running: true, stderr: "head: file not found", exitCode: 1, wantStatus: http.StatusBadGateway, wantError: "file read did not finish"},
		{name: "missing file", stderr: "head: No such file or directory\n", exitCode: 1, wantStatus: http.StatusNotFound, wantError: "head: No such file or directory"},
		{name: "missing file with alternate diagnostic", stderr: "head: file not found\n", exitCode: 1, wantStatus: http.StatusNotFound, wantError: "head: file not found"},
		{name: "missing head is not a missing file", stderr: "head: not found\n", exitCode: 127, wantStatus: http.StatusInternalServerError, wantError: "head: not found"},
		{name: "unusable head is not a missing file", stderr: "head: No such file or directory\n", exitCode: 126, wantStatus: http.StatusInternalServerError, wantError: "head: No such file or directory"},
		{name: "failure does not return partial stdout", size: 25, stderr: "head: Permission denied\n", exitCode: 1, wantStatus: http.StatusInternalServerError, wantError: "head: Permission denied"},
		{name: "failure without stderr includes exit code", exitCode: 2, wantStatus: http.StatusInternalServerError, wantError: "file read failed (exit code 2)"},
		{name: "inspect failure is reported", inspectErr: errors.New("exec inspect failed"), wantStatus: http.StatusInternalServerError, wantError: "exec inspect failed"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			output := strings.Repeat("x", tc.size) + tc.suffix
			var stream bytes.Buffer
			if _, err := stdcopy.NewStdWriter(&stream, stdcopy.Stdout).Write([]byte(output)); err != nil {
				t.Fatal(err)
			}
			if _, err := stdcopy.NewStdWriter(&stream, stdcopy.Stderr).Write([]byte(tc.stderr)); err != nil {
				t.Fatal(err)
			}
			docker := &fileReadDocker{t: t, stream: &stream, running: tc.running, exitCode: tc.exitCode, inspectErr: tc.inspectErr}
			r := &handlers{app: &config.App{DockerRepo: docker}}
			router := gin.New()
			router.GET("/files/read", r.handleContainerFileRead)
			rec := httptest.NewRecorder()
			router.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/files/read?id=c1&path=-file.txt", nil))

			if rec.Code != tc.wantStatus {
				t.Fatalf("status = %d, want %d", rec.Code, tc.wantStatus)
			}
			var body struct {
				Content   string `json:"content"`
				Truncated *bool  `json:"truncated"`
				Binary    *bool  `json:"binary"`
				MaxBytes  int    `json:"max_bytes"`
				Error     string `json:"error"`
			}
			if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
				t.Fatal(err)
			}
			if tc.wantError != "" {
				if body.Error != tc.wantError || body.Content != "" || body.Truncated != nil || body.Binary != nil {
					t.Fatalf("unexpected error response: %+v", body)
				}
				return
			}
			wantContent := output[:min(len(output), limit)]
			if tc.wantBinary {
				wantContent = ""
			}
			if body.Content != wantContent || body.Truncated == nil || *body.Truncated != (len(output) > limit) ||
				body.Binary == nil || *body.Binary != tc.wantBinary || body.MaxBytes != limit {
				t.Fatalf("unexpected preview: bytes=%d truncated=%v binary=%v max_bytes=%d", len(body.Content), body.Truncated, body.Binary, body.MaxBytes)
			}
		})
	}
}
