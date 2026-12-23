package container

import (
	"archive/tar"
	"bytes"
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/docker/docker/api/types"
	"github.com/docker/docker/api/types/container"
	"github.com/docker/docker/pkg/stdcopy"
	"github.com/gin-gonic/gin"

	"rabbit-panel/config"
	cacherepo "rabbit-panel/repository/cache"
	dockerrepo "rabbit-panel/repository/docker"
	containers "rabbit-panel/service/container"
)

type streamDocker struct {
	dockerrepo.Repository
	tty       bool
	logStream func() io.ReadCloser
	copyResp  func() (io.ReadCloser, types.ContainerPathStat, error)
	logsOpts  *container.LogsOptions
}

func (m *streamDocker) ContainerInspect(context.Context, string) (types.ContainerJSON, error) {
	return types.ContainerJSON{
		Config: &container.Config{Tty: m.tty},
	}, nil
}

func (m *streamDocker) ContainerLogs(_ context.Context, _ string, opts container.LogsOptions) (io.ReadCloser, error) {
	if m.logsOpts != nil {
		*m.logsOpts = opts
	}
	return m.logStream(), nil
}

func (m *streamDocker) CopyFromContainer(context.Context, string, string) (io.ReadCloser, types.ContainerPathStat, error) {
	return m.copyResp()
}

func TestHandleContainerLogs_NonTTYLargeFrameAndStreaming(t *testing.T) {
	gin.SetMode(gin.TestMode)

	// 构造一个超过 64KB 的 stdout 帧 + 紧随其后的 stderr 帧：
	// 旧手工解帧在 size > 65536 时直接 continue 未消耗载荷，导致后续帧全部错位丢弃。
	var muxed bytes.Buffer
	outW := stdcopy.NewStdWriter(&muxed, stdcopy.Stdout)
	errW := stdcopy.NewStdWriter(&muxed, stdcopy.Stderr)
	largePayload := strings.Repeat("A", 70*1024) + "\n"
	if _, err := outW.Write([]byte(largePayload)); err != nil {
		t.Fatal(err)
	}
	if _, err := errW.Write([]byte("after-large-frame-ok\n")); err != nil {
		t.Fatal(err)
	}
	rawBytes := muxed.Bytes()

	for _, follow := range []string{"true", "false"} {
		mock := &streamDocker{
			tty: false,
			logStream: func() io.ReadCloser {
				return io.NopCloser(bytes.NewReader(rawBytes))
			},
		}
		app := &config.App{
			DockerRepo:       mock,
			CacheRepo:        cacherepo.New(),
			ContainerService: containers.New(mock, cacherepo.New()),
		}
		r := &handlers{app: app}
		engine := gin.New()
		engine.GET("/api/containers/logs", r.handleContainerLogs)

		req := httptest.NewRequest(http.MethodGet, "/api/containers/logs?id=c1&follow="+follow, nil)
		rec := httptest.NewRecorder()
		engine.ServeHTTP(rec, req)

		if rec.Code != http.StatusOK {
			t.Fatalf("follow=%s: expected 200, got %d", follow, rec.Code)
		}
		body := rec.Body.String()
		if !strings.Contains(body, "data: after-large-frame-ok\n\n") {
			t.Fatalf("follow=%s: trailing stderr frame lost or desynced after >64KB frame", follow)
		}
		if strings.Count(body, "A") != 70*1024 {
			t.Fatalf("follow=%s: expected all 70KB 'A' bytes streamed, got %d", follow, strings.Count(body, "A"))
		}
	}
}

func TestHandleContainerLogs_TTYRawStream(t *testing.T) {
	gin.SetMode(gin.TestMode)

	mock := &streamDocker{
		tty: true,
		logStream: func() io.ReadCloser {
			return io.NopCloser(strings.NewReader("tty-line-1\r\ntty-line-2\r\n"))
		},
	}
	app := &config.App{
		DockerRepo:       mock,
		CacheRepo:        cacherepo.New(),
		ContainerService: containers.New(mock, cacherepo.New()),
	}
	r := &handlers{app: app}
	engine := gin.New()
	engine.GET("/api/containers/logs", r.handleContainerLogs)

	req := httptest.NewRequest(http.MethodGet, "/api/containers/logs?id=tty1&follow=true", nil)
	rec := httptest.NewRecorder()
	engine.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d", rec.Code)
	}
	body := rec.Body.String()
	if !strings.Contains(body, "data: tty-line-1\n\n") || !strings.Contains(body, "data: tty-line-2\n\n") {
		t.Fatalf("TTY raw log lines corrupted: %q", body)
	}
}

func TestHandleContainerLogs_TimestampsParameterAndHeader(t *testing.T) {
	gin.SetMode(gin.TestMode)

	for _, tc := range []struct {
		query      string
		wantTS     bool
		wantHeader string
	}{
		{"", true, "true"},
		{"&timestamps=true", true, "true"},
		{"&timestamps=TRUE", true, "true"},
		{"&timestamps=1", true, "true"},
		{"&timestamps=false", false, "false"},
		{"&timestamps=FALSE", false, "false"},
		{"&timestamps=0", false, "false"},
	} {
		var got container.LogsOptions
		mock := &streamDocker{
			tty:      true,
			logsOpts: &got,
			logStream: func() io.ReadCloser {
				return io.NopCloser(strings.NewReader("line\n"))
			},
		}
		app := &config.App{
			DockerRepo:       mock,
			CacheRepo:        cacherepo.New(),
			ContainerService: containers.New(mock, cacherepo.New()),
		}
		r := &handlers{app: app}
		engine := gin.New()
		engine.GET("/api/containers/logs", r.handleContainerLogs)

		req := httptest.NewRequest(http.MethodGet, "/api/containers/logs?id=c1&follow=true"+tc.query, nil)
		rec := httptest.NewRecorder()
		engine.ServeHTTP(rec, req)

		if rec.Code != http.StatusOK {
			t.Fatalf("query %q: expected 200, got %d: %s", tc.query, rec.Code, rec.Body.String())
		}
		if got.Timestamps != tc.wantTS {
			t.Fatalf("query %q: Timestamps = %v, want %v", tc.query, got.Timestamps, tc.wantTS)
		}
		if rec.Header().Get("X-Log-Timestamps") != tc.wantHeader {
			t.Fatalf("query %q: X-Log-Timestamps = %q, want %q", tc.query, rec.Header().Get("X-Log-Timestamps"), tc.wantHeader)
		}
	}
}

func TestHandleContainerLogs_InvalidTimestampsReturnsBadRequest(t *testing.T) {
	gin.SetMode(gin.TestMode)

	mock := &streamDocker{
		tty: true,
		logStream: func() io.ReadCloser {
			return io.NopCloser(strings.NewReader("line\n"))
		},
	}
	app := &config.App{
		DockerRepo:       mock,
		CacheRepo:        cacherepo.New(),
		ContainerService: containers.New(mock, cacherepo.New()),
	}
	r := &handlers{app: app}
	engine := gin.New()
	engine.GET("/api/containers/logs", r.handleContainerLogs)

	req := httptest.NewRequest(http.MethodGet, "/api/containers/logs?id=c1&timestamps=maybe", nil)
	rec := httptest.NewRecorder()
	engine.ServeHTTP(rec, req)

	if rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400, got %d: %s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Header().Get("Content-Type"), "application/json") || !strings.Contains(rec.Body.String(), `"error"`) {
		t.Fatalf("expected JSON error, got header=%q body=%q", rec.Header().Get("Content-Type"), rec.Body.String())
	}
}

func TestHandleContainerFileDownload_DirectoryAndRegularFile(t *testing.T) {
	gin.SetMode(gin.TestMode)

	// 1. 目录下载：CopyFromContainer 返回包含目录头(0字节)与子文件的完整 tar 归档
	var dirTar bytes.Buffer
	tw := tar.NewWriter(&dirTar)
	_ = tw.WriteHeader(&tar.Header{Name: "mydir/", Typeflag: tar.TypeDir, Mode: 0755, Size: 0})
	_ = tw.WriteHeader(&tar.Header{Name: "mydir/hello.txt", Typeflag: tar.TypeReg, Mode: 0644, Size: 11})
	_, _ = tw.Write([]byte("hello world"))
	_ = tw.Close()
	dirTarBytes := dirTar.Bytes()

	mockDir := &streamDocker{
		copyResp: func() (io.ReadCloser, types.ContainerPathStat, error) {
			return io.NopCloser(bytes.NewReader(dirTarBytes)), types.ContainerPathStat{
				Name: "mydir",
				Mode: os.ModeDir | 0755,
			}, nil
		},
	}
	r := &handlers{app: &config.App{DockerRepo: mockDir}}
	engine := gin.New()
	engine.GET("/api/containers/files/download", r.handleContainerFileDownload)

	req := httptest.NewRequest(http.MethodGet, "/api/containers/files/download?id=c1&path=/app/mydir", nil)
	rec := httptest.NewRecorder()
	engine.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("dir download expected 200, got %d", rec.Code)
	}
	if rec.Body.Len() == 0 {
		t.Fatal("dir download returned 0 bytes")
	}
	// 验证响应体是可解包的完整 tar 归档且包含子文件内容
	tr := tar.NewReader(bytes.NewReader(rec.Body.Bytes()))
	foundFile := false
	for {
		hdr, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatalf("invalid tar returned for directory download: %v", err)
		}
		if hdr.Name == "mydir/hello.txt" {
			data, _ := io.ReadAll(tr)
			if string(data) != "hello world" {
				t.Fatalf("unexpected file data inside dir tar: %q", string(data))
			}
			foundFile = true
		}
	}
	if !foundFile {
		t.Fatal("directory tar response missing mydir/hello.txt")
	}

	// 2. 单文件下载：解出单文件正文
	var fileTar bytes.Buffer
	ftw := tar.NewWriter(&fileTar)
	_ = ftw.WriteHeader(&tar.Header{Name: "note.txt", Typeflag: tar.TypeReg, Mode: 0644, Size: 5})
	_, _ = ftw.Write([]byte("12345"))
	_ = ftw.Close()

	mockFile := &streamDocker{
		copyResp: func() (io.ReadCloser, types.ContainerPathStat, error) {
			return io.NopCloser(bytes.NewReader(fileTar.Bytes())), types.ContainerPathStat{
				Name: "note.txt",
				Mode: 0644,
			}, nil
		},
	}
	r2 := &handlers{app: &config.App{DockerRepo: mockFile}}
	engine2 := gin.New()
	engine2.GET("/api/containers/files/download", r2.handleContainerFileDownload)

	req2 := httptest.NewRequest(http.MethodGet, "/api/containers/files/download?id=c1&path=/app/note.txt", nil)
	rec2 := httptest.NewRecorder()
	engine2.ServeHTTP(rec2, req2)

	if rec2.Code != http.StatusOK || rec2.Body.String() != "12345" {
		t.Fatalf("regular file download got %d %q, want 200 \"12345\"", rec2.Code, rec2.Body.String())
	}
}

func TestHandleContainerFileWrite_SizeLimit(t *testing.T) {
	gin.SetMode(gin.TestMode)

	r := &handlers{app: &config.App{DockerRepo: &streamDocker{}}}
	engine := gin.New()
	engine.POST("/api/containers/files/write", r.handleContainerFileWrite)

	oversized := `{"container_id":"c1","path":"/tmp/big.txt","content":"` + strings.Repeat("x", maxContainerWriteBodyBytes+1024) + `"}`
	req := httptest.NewRequest(http.MethodPost, "/api/containers/files/write", strings.NewReader(oversized))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	engine.ServeHTTP(rec, req)

	if rec.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("expected 413 for oversized write body, got %d: %s", rec.Code, rec.Body.String())
	}
}
