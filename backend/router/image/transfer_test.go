package image

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/docker/docker/api/types"
	"github.com/gin-gonic/gin"

	"rabbit-panel/config"
	"rabbit-panel/repository/cache"
	dockerrepo "rabbit-panel/repository/docker"
	"rabbit-panel/service/docker"
)

type transferDocker struct {
	dockerrepo.Repository
	saveIDs   []string
	saveBody  io.ReadCloser
	saveErr   error
	loadInput []byte
	loadQuiet bool
	loadResp  types.ImageLoadResponse
	loadErr   error
}

func (d *transferDocker) ImageSave(_ context.Context, imageIDs []string) (io.ReadCloser, error) {
	d.saveIDs = append([]string(nil), imageIDs...)
	if d.saveErr != nil {
		return nil, d.saveErr
	}
	return d.saveBody, nil
}

func (d *transferDocker) ImageLoad(_ context.Context, input io.Reader, quiet bool) (types.ImageLoadResponse, error) {
	d.loadQuiet = quiet
	data, err := io.ReadAll(input)
	if err != nil {
		return types.ImageLoadResponse{}, err
	}
	d.loadInput = data
	return d.loadResp, d.loadErr
}

func newTransferEngine(repo *transferDocker) *gin.Engine {
	gin.SetMode(gin.TestMode)
	engine := gin.New()
	RegisterOperations(engine.Group("/api"), &config.App{
		ImageService: docker.NewImageService(repo, cache.New()),
	})
	return engine
}

func TestImagesExportRejectsMissingID(t *testing.T) {
	repo := &transferDocker{}
	engine := newTransferEngine(repo)
	rec := httptest.NewRecorder()
	engine.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/images/export", strings.NewReader(`{"id":"   "}`)))
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("code=%d body=%s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), "不能为空") {
		t.Fatalf("body=%s", rec.Body.String())
	}
	if len(repo.saveIDs) != 0 {
		t.Fatalf("unexpected save ids %v", repo.saveIDs)
	}
}

func TestImagesExportStreamsArchiveWithSanitizedFilename(t *testing.T) {
	archive := bytes.Repeat([]byte("tar-stream-data"), 1024)
	repo := &transferDocker{saveBody: io.NopCloser(bytes.NewReader(archive))}
	engine := newTransferEngine(repo)
	rec := httptest.NewRecorder()
	body := `{"id":"sha256:abc123","name":"registry.example.com/team/my app:v1"}`
	engine.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/images/export", strings.NewReader(body)))

	if rec.Code != http.StatusOK {
		t.Fatalf("code=%d body=%s", rec.Code, rec.Body.String())
	}
	if !bytes.Equal(rec.Body.Bytes(), archive) {
		t.Fatalf("archive bytes mismatch: got %d bytes", rec.Body.Len())
	}
	if got := rec.Header().Get("Content-Type"); got != "application/x-tar" {
		t.Fatalf("Content-Type=%q", got)
	}
	if got := rec.Header().Get("Cache-Control"); got != "private, no-store" {
		t.Fatalf("Cache-Control=%q", got)
	}
	disposition := rec.Header().Get("Content-Disposition")
	if !strings.HasPrefix(disposition, "attachment") || !strings.Contains(disposition, "registry.example.com_team_my_app_v1.tar") {
		t.Fatalf("Content-Disposition=%q", disposition)
	}
	if len(repo.saveIDs) != 1 || repo.saveIDs[0] != "sha256:abc123" {
		t.Fatalf("save ids=%v", repo.saveIDs)
	}
}

func TestImagesExportReturnsDockerError(t *testing.T) {
	repo := &transferDocker{saveErr: errors.New("docker daemon unavailable")}
	engine := newTransferEngine(repo)
	rec := httptest.NewRecorder()
	engine.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/images/export", strings.NewReader(`{"id":"nginx:latest"}`)))
	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("code=%d body=%s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), "docker daemon unavailable") {
		t.Fatalf("body=%s", rec.Body.String())
	}
}

func TestImagesImportRejectsNonMultipartRequest(t *testing.T) {
	engine := newTransferEngine(&transferDocker{})
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/api/images/import", strings.NewReader(`{"not":"multipart"}`))
	req.Header.Set("Content-Type", "application/json")
	engine.ServeHTTP(rec, req)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("code=%d body=%s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), "请上传有效的镜像 tar 文件") {
		t.Fatalf("body=%s", rec.Body.String())
	}
}

func TestImagesImportRejectsMissingFilePart(t *testing.T) {
	engine := newTransferEngine(&transferDocker{})
	var body bytes.Buffer
	writer := multipart.NewWriter(&body)
	_ = writer.WriteField("name", "nginx")
	_ = writer.Close()
	req := httptest.NewRequest(http.MethodPost, "/api/images/import", &body)
	req.Header.Set("Content-Type", writer.FormDataContentType())
	rec := httptest.NewRecorder()
	engine.ServeHTTP(rec, req)
	if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "缺少镜像文件") {
		t.Fatalf("code=%d body=%s", rec.Code, rec.Body.String())
	}
}

func buildImportRequest(t *testing.T, archive []byte) *http.Request {
	t.Helper()
	var body bytes.Buffer
	writer := multipart.NewWriter(&body)
	if err := writer.WriteField("name", "ignored"); err != nil {
		t.Fatal(err)
	}
	part, err := writer.CreateFormFile("file", "image.tar")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := part.Write(archive); err != nil {
		t.Fatal(err)
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest(http.MethodPost, "/api/images/import", &body)
	req.Header.Set("Content-Type", writer.FormDataContentType())
	return req
}

func TestImagesImportStreamsArchiveToDocker(t *testing.T) {
	archive := bytes.Repeat([]byte("tar-upload-"), 512)
	stream := `{"stream":"Loaded image: app:latest\n"}` + "\n" + `{"status":"Loading layer"}`
	repo := &transferDocker{
		loadResp: types.ImageLoadResponse{Body: io.NopCloser(strings.NewReader(stream))},
	}
	engine := newTransferEngine(repo)
	rec := httptest.NewRecorder()
	engine.ServeHTTP(rec, buildImportRequest(t, archive))

	if rec.Code != http.StatusOK {
		t.Fatalf("code=%d body=%s", rec.Code, rec.Body.String())
	}
	var result struct {
		Status   string   `json:"status"`
		Messages []string `json:"messages"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &result); err != nil {
		t.Fatal(err)
	}
	if result.Status != "success" || len(result.Messages) != 2 || result.Messages[0] != "Loaded image: app:latest" || result.Messages[1] != "Loading layer" {
		t.Fatalf("result=%+v", result)
	}
	if !bytes.Equal(repo.loadInput, archive) || repo.loadQuiet {
		t.Fatalf("load input mismatch: got %d bytes, quiet=%v", len(repo.loadInput), repo.loadQuiet)
	}
}

func TestImagesImportReturnsEmptyMessagesArray(t *testing.T) {
	repo := &transferDocker{
		loadResp: types.ImageLoadResponse{Body: io.NopCloser(strings.NewReader(""))},
	}
	engine := newTransferEngine(repo)
	rec := httptest.NewRecorder()
	engine.ServeHTTP(rec, buildImportRequest(t, []byte("tar")))
	if rec.Code != http.StatusOK {
		t.Fatalf("code=%d body=%s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), `"messages":[]`) {
		t.Fatalf("body=%s", rec.Body.String())
	}
}

func TestImagesImportReturnsDockerErrorLine(t *testing.T) {
	repo := &transferDocker{
		loadResp: types.ImageLoadResponse{Body: io.NopCloser(strings.NewReader(`{"error":"invalid tar archive"}`))},
	}
	engine := newTransferEngine(repo)
	rec := httptest.NewRecorder()
	engine.ServeHTTP(rec, buildImportRequest(t, []byte("broken")))
	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("code=%d body=%s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), "invalid tar archive") {
		t.Fatalf("body=%s", rec.Body.String())
	}
}

func TestSanitizeImageArchiveName(t *testing.T) {
	for _, tt := range []struct {
		name, display, fallback, want string
	}{
		{"plain tag", "nginx:latest", "", "nginx_latest.tar"},
		{"slashes and colon", "registry.example.com/team/app:v1", "", "registry.example.com_team_app_v1.tar"},
		{"path traversal", "../evil/path", "", "evil_path.tar"},
		{"windows traversal", `..\..\evil\file`, "", "evil_file.tar"},
		{"fallback id", "", "sha256:abcdef", "sha256_abcdef.tar"},
		{"empty", "", "", "image.tar"},
		{"only separators", "///...", "", "image.tar"},
		{"trim spaces", "  nginx  ", "", "nginx.tar"},
		{"long name capped", strings.Repeat("a", 200), "", strings.Repeat("a", 92) + ".tar"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			got := sanitizeImageArchiveName(tt.display, tt.fallback)
			if got != tt.want {
				t.Fatalf("got %q want %q", got, tt.want)
			}
			if len(got) > maxImageArchiveNameLen {
				t.Fatalf("name too long: %d", len(got))
			}
		})
	}
}
