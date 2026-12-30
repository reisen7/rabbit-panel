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
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/docker/docker/api/types"
	"github.com/docker/docker/client"
	"github.com/docker/docker/errdefs"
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
	t             *testing.T
	execCalled    bool
	gotID         string
	gotCmd        []string
	copyCalled    bool
	copyDirPath   string
	copyTarName   string
	copyContent   string
	original      *tar.Header
	inspectErr    error
	inspectedPath string
	savedHeader   *tar.Header
	copyErr       error
}

func (d *fileOpsDocker) ContainerInspect(_ context.Context, id string) (types.ContainerJSON, error) {
	return types.ContainerJSON{ContainerJSONBase: &types.ContainerJSONBase{ID: id, State: &types.ContainerState{Running: true}}}, nil
}

func (d *fileOpsDocker) ContainerExecInspect(context.Context, string) (types.ContainerExecInspect, error) {
	return types.ContainerExecInspect{}, nil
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

func (d *fileOpsDocker) CopyFromContainer(_ context.Context, id, src string) (io.ReadCloser, types.ContainerPathStat, error) {
	d.inspectedPath = src
	if d.inspectErr != nil {
		return nil, types.ContainerPathStat{}, d.inspectErr
	}
	if d.original == nil {
		return nil, types.ContainerPathStat{}, errdefs.NotFound(errors.New("not found"))
	}
	var buf bytes.Buffer
	tw := tar.NewWriter(&buf)
	h := *d.original
	if h.Typeflag == tar.TypeReg {
		h.Size = int64(len(d.copyContent))
	}
	if err := tw.WriteHeader(&h); err != nil {
		d.t.Fatal(err)
	}
	if h.Size > 0 {
		if _, err := tw.Write([]byte(d.copyContent)); err != nil {
			d.t.Fatal(err)
		}
	}
	if err := tw.Close(); err != nil {
		d.t.Fatal(err)
	}
	return io.NopCloser(&buf), types.ContainerPathStat{}, nil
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
	d.savedHeader = hdr
	d.copyTarName = hdr.Name
	data, err := io.ReadAll(tr)
	if err != nil {
		return err
	}
	d.copyContent = string(data)
	err = d.copyErr
	d.copyErr = nil
	return err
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
		if docker.copyDirPath != "/tmp/uploads" || !strings.HasPrefix(docker.copyTarName, ".rabbit-upload-") ||
			!isValidContainerFileName(docker.copyTarName) || docker.copyContent != "hello" {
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

func TestContainerFileEditsAndUploadsPreserveOwnersAndRejectConflicts(t *testing.T) {
	gin.SetMode(gin.TestMode)
	const upload = `{"container_id":"c1","path":"/app","filename":"run","content":"bmV3"}`
	const overwrite = `{"container_id":"c1","path":"/app","filename":"run","content":"bmV3","overwrite":true}`
	const edit = `{"container_id":"c1","path":"/app/run","content":"new"}`
	for _, tc := range []struct {
		name, body          string
		kind                byte
		status              int
		inspectErr, copyErr error
	}{
		{name: "edit executable", body: edit, kind: tar.TypeReg, status: 200},
		{name: "unconfirmed upload", body: upload, kind: tar.TypeReg, status: 409},
		{name: "confirmed upload", body: overwrite, kind: tar.TypeReg, status: 200},
		{name: "reject directory upload", body: overwrite, kind: tar.TypeDir, status: 400},
		{name: "reject directory edit", body: edit, kind: tar.TypeDir, status: 400},
		{name: "reject symlink", body: edit, kind: tar.TypeSymlink, status: 400},
		{name: "reject FIFO", body: edit, kind: tar.TypeFifo, status: 400},
		{name: "reject device", body: edit, kind: tar.TypeChar, status: 400},
		{name: "inspection failed", body: edit, kind: tar.TypeReg, status: 500, inspectErr: errors.New("inspection failed")},
		{name: "upload inspection failed", body: upload, kind: tar.TypeReg, status: 500, inspectErr: errors.New("inspection failed")},
		{name: "write failed after extraction restores original", body: edit, kind: tar.TypeReg, status: 500, copyErr: errors.New("extract failed")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d := &fileOpsDocker{t: t, copyContent: "old", inspectErr: tc.inspectErr, copyErr: tc.copyErr,
				original: &tar.Header{Name: "run", Typeflag: tc.kind, Mode: 0755, Uid: 1000, Gid: 1000, Uname: "app", Gname: "users"}}
			h := handlers{app: &config.App{DockerRepo: d}}
			engine := gin.New()
			engine.POST("/upload", h.handleContainerFileUpload)
			engine.POST("/write", h.handleContainerFileWrite)
			route := "/upload"
			if tc.body == edit {
				route = "/write"
			}
			rec := httptest.NewRecorder()
			engine.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, route, strings.NewReader(tc.body)))
			if rec.Code != tc.status || d.inspectedPath != "/app/run" {
				t.Fatalf("status=%d body=%s inspected=%q", rec.Code, rec.Body, d.inspectedPath)
			}
			if tc.status == 409 {
				var conflict map[string]any
				if err := json.Unmarshal(rec.Body.Bytes(), &conflict); err != nil || conflict["code"] != "file_exists" || conflict["path"] != "/app/run" || conflict["error"] != "目标文件已存在" || conflict["exists"] != true {
					t.Fatalf("wrong conflict: %s", rec.Body)
				}
			}
			if tc.status != 200 && (d.copyContent != "old" || d.copyCalled != (tc.copyErr != nil)) {
				t.Fatalf("original changed: content=%q copied=%v", d.copyContent, d.copyCalled)
			}
			if tc.status == 200 && d.copyContent != "new" {
				t.Fatalf("content=%q", d.copyContent)
			}
			if d.copyCalled {
				got := d.savedHeader
				if got.Name != "run" || got.Mode != 0755 || got.Uid != 1000 || got.Gid != 1000 || got.Uname != "app" || got.Gname != "users" {
					t.Fatalf("metadata lost: %+v", got)
				}
			}
		})
	}
}

func TestContainerUploadUsesDockerHEADAndOnlyCreatesOnNotFound(t *testing.T) {
	gin.SetMode(gin.TestMode)
	for _, tc := range []struct{ stat, want int }{{200, 409}, {404, 200}, {500, 500}} {
		t.Run(http.StatusText(tc.stat), func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != http.MethodHead || !strings.HasSuffix(r.URL.Path, "/containers/c1/archive") || r.URL.Query().Get("path") != "/app/run" {
					t.Errorf("unexpected Docker request: %s %v", r.Method, r.URL)
				}
				w.Header().Set("X-Docker-Container-Path-Stat", base64.StdEncoding.EncodeToString([]byte(`{"name":"run","mode":493}`)))
				w.WriteHeader(tc.stat)
			}))
			defer server.Close()
			cli, err := client.NewClientWithOpts(client.WithHost(server.URL), client.WithVersion("1.44"))
			if err != nil {
				t.Fatal(err)
			}
			defer cli.Close()
			d := &fileOpsDocker{t: t}
			h := handlers{app: &config.App{Docker: cli, DockerRepo: d}}
			engine := gin.New()
			engine.POST("/upload", h.handleContainerFileUpload)
			rec := httptest.NewRecorder()
			engine.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/upload", strings.NewReader(`{"container_id":"c1","path":"/app","filename":"run","content":"bmV3"}`)))
			if rec.Code != tc.want || d.copyCalled != (tc.stat == 404) || d.inspectedPath != "" {
				t.Fatalf("status=%d body=%s copied=%v inspected=%q", rec.Code, rec.Body, d.copyCalled, d.inspectedPath)
			}
			if d.copyCalled && (d.savedHeader.Mode != 0644 || d.copyContent != "new") {
				t.Fatalf("unexpected new file: %+v, %q", d.savedHeader, d.copyContent)
			}
		})
	}
}

// Each request has its own Docker client, but all clients see the same volume.
type uploadDocker struct {
	*fileOpsDocker
	fullID, dir                    string
	ready                          *sync.WaitGroup
	lateConflict, stopped, noTools bool
}

func (d *uploadDocker) ContainerInspect(_ context.Context, ref string) (types.ContainerJSON, error) {
	if ref != "web" && !strings.HasPrefix(d.fullID, ref) {
		return types.ContainerJSON{}, errors.New("unexpected reference")
	}
	if d.ready != nil {
		d.ready.Done()
		d.ready.Wait()
	}
	return types.ContainerJSON{ContainerJSONBase: &types.ContainerJSONBase{
		ID: d.fullID, State: &types.ContainerState{Running: !d.stopped},
	}}, nil
}

func (d *uploadDocker) CopyFromContainer(_ context.Context, id, src string) (io.ReadCloser, types.ContainerPathStat, error) {
	if id != d.fullID || src != "/app/run" {
		return nil, types.ContainerPathStat{}, errors.New("noncanonical inspection")
	}
	f, err := os.Open(filepath.Join(d.dir, "run"))
	if err != nil {
		return nil, types.ContainerPathStat{}, errdefs.NotFound(err)
	}
	return f, types.ContainerPathStat{}, nil
}

func (d *uploadDocker) CopyToContainer(ctx context.Context, id, dir string, data io.Reader, opts types.CopyToContainerOptions) error {
	if id != d.fullID || dir != "/app" {
		return errors.New("noncanonical upload")
	}
	if err := d.fileOpsDocker.CopyToContainer(ctx, id, dir, data, opts); err != nil {
		return err
	}
	if d.lateConflict {
		// Another container sharing the volume won after our initial stat.
		if err := os.WriteFile(filepath.Join(d.dir, "run"), []byte("other"), 0600); err != nil {
			return err
		}
	}
	return os.WriteFile(filepath.Join(d.dir, path.Base(d.copyTarName)), []byte(d.copyContent), 0600)
}

func (d *uploadDocker) ContainerExecInspect(context.Context, string) (types.ContainerExecInspect, error) {
	cmd := d.gotCmd
	if d.gotID != d.fullID || d.stopped {
		return types.ContainerExecInspect{}, errors.New("invalid exec target")
	}
	tmp := filepath.Join(d.dir, path.Base(d.copyTarName))
	stage := path.Join("/app", d.copyTarName)
	switch {
	case cmd[0] == "sh":
		if d.noTools {
			return types.ContainerExecInspect{ExitCode: 127}, nil
		}
	case slices.Equal(cmd, []string{"ln", "-T", "--", stage, "/app/run"}):
		if err := os.Link(tmp, filepath.Join(d.dir, "run")); err != nil {
			return types.ContainerExecInspect{ExitCode: 1}, nil
		}
	case slices.Equal(cmd, []string{"rm", "-f", "--", stage}):
		if err := os.Remove(tmp); err != nil && !errors.Is(err, os.ErrNotExist) {
			return types.ContainerExecInspect{}, err
		}
	default:
		return types.ContainerExecInspect{}, errors.New("unexpected command: " + strings.Join(cmd, " "))
	}
	return types.ContainerExecInspect{}, nil
}

func createUpload(d *uploadDocker, id, content string) *httptest.ResponseRecorder {
	h := handlers{app: &config.App{DockerRepo: d}}
	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	body, _ := json.Marshal(gin.H{"container_id": id, "path": "/app", "filename": "run", "overwrite": false, "content": base64.StdEncoding.EncodeToString([]byte(content))})
	c.Request = httptest.NewRequest(http.MethodPost, "/upload", bytes.NewReader(body))
	h.handleContainerFileUpload(c)
	return rec
}

func assertUploadConflict(t *testing.T, rec *httptest.ResponseRecorder, dir, want string) {
	t.Helper()
	var conflict map[string]any
	if rec.Code != 409 || json.Unmarshal(rec.Body.Bytes(), &conflict) != nil || len(conflict) != 4 ||
		conflict["code"] != "file_exists" || conflict["exists"] != true || conflict["error"] != "目标文件已存在" || conflict["path"] != "/app/run" {
		t.Fatalf("status=%d body=%s", rec.Code, rec.Body)
	}
	files, err := os.ReadDir(dir)
	if err != nil || len(files) != 1 || files[0].Name() != "run" {
		t.Fatalf("staged files left behind: %v err=%v", files, err)
	}
	if data, err := os.ReadFile(filepath.Join(dir, "run")); err != nil || string(data) != want {
		t.Fatalf("winner overwritten: got %q err=%v want %q", data, err, want)
	}
}

func TestConcurrentContainerUploadAliasesUseOneCanonicalLock(t *testing.T) {
	gin.SetMode(gin.TestMode)
	dir := t.TempDir()
	fullID := strings.Repeat("abcd", 16)
	var ready, done sync.WaitGroup
	refs := []string{fullID[:12], fullID, "web"}
	ready.Add(len(refs))
	clients := make([]*uploadDocker, len(refs))
	responses := make([]*httptest.ResponseRecorder, len(refs))
	for i, ref := range refs {
		clients[i] = &uploadDocker{fileOpsDocker: &fileOpsDocker{t: t}, fullID: fullID, dir: dir, ready: &ready}
		done.Go(func() { responses[i] = createUpload(clients[i], ref, ref) })
	}
	done.Wait()
	winner, copies := "", 0
	for i, rec := range responses {
		if clients[i].copyCalled {
			copies++
		}
		if rec.Code == 200 {
			winner = refs[i]
		}
	}
	if copies != 1 || winner == "" {
		t.Fatalf("copies=%d winner=%q responses=%v", copies, winner, responses)
	}
	for i, rec := range responses {
		if refs[i] != winner {
			assertUploadConflict(t, rec, dir, winner)
		}
	}
}

func TestContainerUploadLateConflictPreservesSharedVolumeFile(t *testing.T) {
	d := &uploadDocker{fileOpsDocker: &fileOpsDocker{t: t}, fullID: "c1", dir: t.TempDir(), lateConflict: true}
	rec := createUpload(d, "c1", "new")
	assertUploadConflict(t, rec, d.dir, "other")
}

func TestContainerUploadWithoutAtomicInstallFailsBeforeStaging(t *testing.T) {
	for _, stopped := range []bool{true, false} {
		d := &uploadDocker{fileOpsDocker: &fileOpsDocker{t: t}, fullID: "c1", dir: t.TempDir(), stopped: stopped, noTools: !stopped}
		rec := createUpload(d, "c1", "new")
		if rec.Code < 400 || d.copyCalled {
			t.Fatalf("stopped=%v status=%d copy=%v", stopped, rec.Code, d.copyCalled)
		}
	}
}
