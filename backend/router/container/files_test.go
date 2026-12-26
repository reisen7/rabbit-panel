package container

import (
	"archive/tar"
	"bufio"
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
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
	chineseCut := strings.Repeat("a", limit-1) + "中"
	chineseWant := strings.Repeat("a", limit-1)
	for _, tc := range []struct {
		name        string
		size        int
		suffix      string
		raw         string
		wantContent string
		stderr      string
		running     bool
		exitCode    int
		inspectErr  error
		wantStatus  int
		wantError   string
		wantBinary  bool
	}{
		{name: "empty file is complete", wantStatus: http.StatusOK},
		{name: "small file is returned in full", size: 25, wantStatus: http.StatusOK},
		{name: "valid UTF-8 is returned in full", suffix: "测试", wantStatus: http.StatusOK},
		{name: "invalid UTF-8 is binary", suffix: "\xff", wantStatus: http.StatusOK, wantBinary: true},
		{name: "text containing NUL is binary", suffix: "prefix\x00tail", wantStatus: http.StatusOK, wantBinary: true},
		{name: "file exactly at limit is complete", size: limit, wantStatus: http.StatusOK},
		{name: "file over limit is capped and marked truncated", size: limit + 1, wantStatus: http.StatusOK},
		{
			name:       "over-limit file containing NUL early is binary",
			raw:        strings.Repeat("x", limit-1) + "\x00tail",
			wantStatus: http.StatusOK,
			wantBinary: true,
		},
		{
			name:       "over-limit file containing invalid UTF-8 early is binary",
			raw:        strings.Repeat("x", limit-1) + "\xfftail",
			wantStatus: http.StatusOK,
			wantBinary: true,
		},
		{
			name:        "over-limit UTF-8 cut inside a 3-byte character is text",
			raw:         chineseCut,
			wantContent: chineseWant,
			wantStatus:  http.StatusOK,
		},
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
			output := tc.raw
			if output == "" {
				output = strings.Repeat("x", tc.size) + tc.suffix
			}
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
			if tc.wantContent != "" {
				wantContent = tc.wantContent
			}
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

func TestIsBinaryPreview(t *testing.T) {
	for _, tc := range []struct {
		name      string
		data      []byte
		truncated bool
		want      bool
	}{
		{name: "plain text", data: []byte("hello"), want: false},
		{name: "NUL is binary even when truncated", data: []byte("a\x00b"), truncated: true, want: true},
		{name: "NUL before truncated tail is binary", data: append(bytes.Repeat([]byte("x"), 16), 0), truncated: true, want: true},
		{name: "invalid byte at end stays binary when truncated", data: []byte("abc\xff"), truncated: true, want: true},
		{name: "invalid byte inside stays binary when truncated", data: []byte("a\xffbc"), truncated: true, want: true},
		{name: "incomplete 3-byte char at end is tolerated when truncated", data: []byte("ab\xe4\xb8"), truncated: true, want: false},
		{name: "incomplete 4-byte char at end is tolerated when truncated", data: []byte("ab\xf0\x9f\x98"), truncated: true, want: false},
		{name: "overlong prefix stays binary when truncated", data: []byte("ab\xe0\x80"), truncated: true, want: true},
		{name: "surrogate prefix stays binary when truncated", data: []byte("ab\xed\xa0"), truncated: true, want: true},
		{name: "invalid lead stays binary when truncated", data: []byte("ab\xf5\x80"), truncated: true, want: true},
		{name: "lone continuation byte stays binary when truncated", data: []byte("ab\x80"), truncated: true, want: true},
		{name: "incomplete char without truncation is binary", data: []byte("ab\xe4\xb8"), truncated: false, want: true},
		{name: "complete multi-byte char is text", data: []byte("ab中"), truncated: true, want: false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := isBinaryPreview(tc.data, tc.truncated); got != tc.want {
				t.Fatalf("isBinaryPreview(%q, %v) = %v, want %v", tc.data, tc.truncated, got, tc.want)
			}
		})
	}
}

type fileOpsDocker struct {
	dockerrepo.Repository
	t           *testing.T
	execCalled  bool
	gotID       string
	gotCmd      []string
	copyCalled  bool
	copyDirPath string
	copyTarName string
	copyContent string
}

func (d *fileOpsDocker) ContainerExecCreate(_ context.Context, id string, cfg types.ExecConfig) (types.IDResponse, error) {
	d.execCalled = true
	d.gotID = id
	d.gotCmd = slices.Clone(cfg.Cmd)
	return types.IDResponse{ID: "ops-exec"}, nil
}

func (d *fileOpsDocker) ContainerExecAttach(_ context.Context, _ string, _ types.ExecStartCheck) (types.HijackedResponse, error) {
	conn, peer := net.Pipe()
	d.t.Cleanup(func() { peer.Close() })
	return types.HijackedResponse{Conn: conn, Reader: bufio.NewReader(bytes.NewReader(nil))}, nil
}

func (d *fileOpsDocker) CopyToContainer(_ context.Context, id, dstPath string, content io.Reader, _ types.CopyToContainerOptions) error {
	d.copyCalled = true
	d.gotID = id
	d.copyDirPath = dstPath
	tr := tar.NewReader(content)
	hdr, err := tr.Next()
	if err != nil {
		return err
	}
	d.copyTarName = hdr.Name
	data, err := io.ReadAll(tr)
	if err != nil {
		return err
	}
	d.copyContent = string(data)
	return nil
}

func TestHandleContainerFilesList_UsesOptionTerminator(t *testing.T) {
	gin.SetMode(gin.TestMode)
	t.Run("rejects relative and nul paths", func(t *testing.T) {
		for _, badQuery := range []string{"-weird-dir", "../etc", "/tmp/a%00b"} {
			docker := &fileOpsDocker{t: t}
			r := &handlers{app: &config.App{DockerRepo: docker}}
			router := gin.New()
			router.GET("/files/list", r.handleContainerFilesList)

			rec := httptest.NewRecorder()
			router.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/files/list?id=c1&path="+badQuery, nil))
			if rec.Code != http.StatusBadRequest || docker.execCalled {
				t.Fatalf("query %q: status=%d execCalled=%v, want 400 and no exec", badQuery, rec.Code, docker.execCalled)
			}
		}
	})

	t.Run("absolute path uses option terminator", func(t *testing.T) {
		docker := &fileOpsDocker{t: t}
		r := &handlers{app: &config.App{DockerRepo: docker}}
		router := gin.New()
		router.GET("/files/list", r.handleContainerFilesList)

		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/files/list?id=c1&path=/tmp//-weird-dir", nil))
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200: %s", rec.Code, rec.Body.String())
		}
		wantCmd := []string{"ls", "-la", "--", "/tmp/-weird-dir"}
		if !slices.Equal(docker.gotCmd, wantCmd) {
			t.Fatalf("cmd = %v, want %v", docker.gotCmd, wantCmd)
		}
	})
}

func TestHandleContainerFileMkdir_RejectsEmptyAndUsesOptionTerminator(t *testing.T) {
	gin.SetMode(gin.TestMode)
	for _, badPath := range []string{"", "   ", "-pdir", "../tmp", "/tmp/a\x00b"} {
		t.Run("rejects "+badPath, func(t *testing.T) {
			docker := &fileOpsDocker{t: t}
			r := &handlers{app: &config.App{DockerRepo: docker}}
			router := gin.New()
			router.POST("/files/mkdir", r.handleContainerFileMkdir)

			payload, _ := json.Marshal(map[string]string{"container_id": "c1", "path": badPath})
			rec := httptest.NewRecorder()
			router.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/files/mkdir", bytes.NewReader(payload)))
			if rec.Code != http.StatusBadRequest || docker.execCalled {
				t.Fatalf("path %q: status=%d execCalled=%v, want 400 and no exec", badPath, rec.Code, docker.execCalled)
			}
		})
	}

	t.Run("absolute path uses option terminator", func(t *testing.T) {
		docker := &fileOpsDocker{t: t}
		r := &handlers{app: &config.App{DockerRepo: docker}}
		router := gin.New()
		router.POST("/files/mkdir", r.handleContainerFileMkdir)

		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/files/mkdir", strings.NewReader(`{"container_id":"c1","path":"/tmp//-pdir"}`)))
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200", rec.Code)
		}
		wantCmd := []string{"mkdir", "-p", "--", "/tmp/-pdir"}
		if !slices.Equal(docker.gotCmd, wantCmd) {
			t.Fatalf("cmd = %v, want %v", docker.gotCmd, wantCmd)
		}
	})
}

func TestHandleContainerFileDelete_RejectsInvalidAndProtectedPaths(t *testing.T) {
	gin.SetMode(gin.TestMode)
	for _, tc := range []struct {
		name       string
		path       string
		wantStatus int
		wantCmd    []string
	}{
		{name: "empty path rejected", path: "", wantStatus: http.StatusBadRequest},
		{name: "whitespace path rejected", path: "   ", wantStatus: http.StatusBadRequest},
		{name: "dot path rejected", path: ".", wantStatus: http.StatusBadRequest},
		{name: "relative path rejected", path: "etc", wantStatus: http.StatusBadRequest},
		{name: "root rejected", path: "/", wantStatus: http.StatusForbidden},
		{name: "double slash root rejected", path: "//", wantStatus: http.StatusForbidden},
		{name: "cleaned protected path rejected", path: "/app/../etc", wantStatus: http.StatusForbidden},
		{name: "valid path uses option terminator", path: "/tmp//-weird", wantStatus: http.StatusOK, wantCmd: []string{"rm", "-rf", "--", "/tmp/-weird"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			docker := &fileOpsDocker{t: t}
			r := &handlers{app: &config.App{DockerRepo: docker}}
			router := gin.New()
			router.POST("/files/delete", r.handleContainerFileDelete)

			payload, _ := json.Marshal(map[string]string{"container_id": "c1", "path": tc.path})
			rec := httptest.NewRecorder()
			router.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/files/delete", bytes.NewReader(payload)))
			if rec.Code != tc.wantStatus {
				t.Fatalf("status = %d, want %d: %s", rec.Code, tc.wantStatus, rec.Body.String())
			}
			if tc.wantStatus != http.StatusOK && docker.execCalled {
				t.Fatalf("docker exec should not be called for rejected path %q", tc.path)
			}
			if tc.wantCmd != nil && !slices.Equal(docker.gotCmd, tc.wantCmd) {
				t.Fatalf("cmd = %v, want %v", docker.gotCmd, tc.wantCmd)
			}
		})
	}
}

func TestHandleContainerFileUpload_RejectsTraversalAndWritesSafeTarEntry(t *testing.T) {
	gin.SetMode(gin.TestMode)
	b64 := base64.StdEncoding.EncodeToString([]byte("hello"))

	for _, tc := range []struct {
		name     string
		dirPath  string
		filename string
	}{
		{name: "parent traversal filename", dirPath: "/tmp", filename: "../evil.txt"},
		{name: "absolute filename", dirPath: "/tmp", filename: "/etc/cron.d/pwn"},
		{name: "nested slash filename", dirPath: "/tmp", filename: "sub/file.txt"},
		{name: "backslash filename", dirPath: "/tmp", filename: `..\evil.txt`},
		{name: "dot filename", dirPath: "/tmp", filename: "."},
		{name: "empty filename", dirPath: "/tmp", filename: "   "},
		{name: "relative target dir", dirPath: "tmp", filename: "ok.txt"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			docker := &fileOpsDocker{t: t}
			r := &handlers{app: &config.App{DockerRepo: docker}}
			router := gin.New()
			router.POST("/files/upload", r.handleContainerFileUpload)

			payload, _ := json.Marshal(map[string]string{
				"container_id": "c1",
				"path":         tc.dirPath,
				"filename":     tc.filename,
				"content":      b64,
			})
			rec := httptest.NewRecorder()
			router.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/files/upload", bytes.NewReader(payload)))
			if rec.Code != http.StatusBadRequest || docker.copyCalled {
				t.Fatalf("status=%d copyCalled=%v, want 400 and no copy", rec.Code, docker.copyCalled)
			}
		})
	}

	t.Run("valid upload writes clean tar entry", func(t *testing.T) {
		docker := &fileOpsDocker{t: t}
		r := &handlers{app: &config.App{DockerRepo: docker}}
		router := gin.New()
		router.POST("/files/upload", r.handleContainerFileUpload)

		payload, _ := json.Marshal(map[string]string{
			"container_id": "c1",
			"path":         "/tmp//uploads/",
			"filename":     "ok.txt",
			"content":      b64,
		})
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/files/upload", bytes.NewReader(payload)))
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200: %s", rec.Code, rec.Body.String())
		}
		if docker.copyDirPath != "/tmp/uploads" || docker.copyTarName != "ok.txt" || docker.copyContent != "hello" {
			t.Fatalf("unexpected copy: dir=%q name=%q content=%q", docker.copyDirPath, docker.copyTarName, docker.copyContent)
		}
	})
}

func TestHandleContainerFileWrite_RejectsInvalidPathsAndWritesValidFile(t *testing.T) {
	gin.SetMode(gin.TestMode)
	for _, badPath := range []string{"", "   ", "/", "//", "/.", "/tmp/", "/tmp/.", "/tmp/foo/..", "relative.txt", "/tmp/a\x00b"} {
		t.Run("rejects "+badPath, func(t *testing.T) {
			docker := &fileOpsDocker{t: t}
			r := &handlers{app: &config.App{DockerRepo: docker}}
			router := gin.New()
			router.POST("/files/write", r.handleContainerFileWrite)

			payload, _ := json.Marshal(map[string]string{
				"container_id": "c1",
				"path":         badPath,
				"content":      "abc",
			})
			rec := httptest.NewRecorder()
			router.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/files/write", bytes.NewReader(payload)))
			if rec.Code != http.StatusBadRequest || docker.copyCalled {
				t.Fatalf("path %q: status=%d copyCalled=%v, want 400 and no copy", badPath, rec.Code, docker.copyCalled)
			}
		})
	}

	t.Run("valid absolute file path writes tar entry", func(t *testing.T) {
		docker := &fileOpsDocker{t: t}
		r := &handlers{app: &config.App{DockerRepo: docker}}
		router := gin.New()
		router.POST("/files/write", r.handleContainerFileWrite)

		payload, _ := json.Marshal(map[string]string{
			"container_id": "c1",
			"path":         "/app//config.yaml",
			"content":      "key: val\n",
		})
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/files/write", bytes.NewReader(payload)))
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200: %s", rec.Code, rec.Body.String())
		}
		if docker.copyDirPath != "/app" || docker.copyTarName != "config.yaml" || docker.copyContent != "key: val\n" {
			t.Fatalf("unexpected copy: dir=%q name=%q content=%q", docker.copyDirPath, docker.copyTarName, docker.copyContent)
		}
	})
}
