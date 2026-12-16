package image

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/docker/docker/api/types"
	"github.com/gin-gonic/gin"

	"rabbit-panel/config"
	"rabbit-panel/repository/cache"
	dockerrepo "rabbit-panel/repository/docker"
	filerepo "rabbit-panel/repository/file"
	"rabbit-panel/service/docker"
)

type pullDocker struct {
	dockerrepo.Repository
	stream string
}

func (d *pullDocker) ImagePull(context.Context, string, types.ImagePullOptions) (io.ReadCloser, error) {
	return io.NopCloser(strings.NewReader(d.stream)), nil
}

func TestPullResponseDistinguishesUnconfirmedFromDockerError(t *testing.T) {
	t.Chdir(t.TempDir())
	for _, tt := range []struct {
		stream       string
		status       int
		code, detail string
	}{
		{`{"status":"Status: Downloaded newer image for app"}`, http.StatusOK, "", ""},
		{`{"status":"Pull complete","id":"layer"}`, http.StatusBadGateway, "pull_unconfirmed", ""},
		{`{"status":`, http.StatusBadGateway, "pull_unconfirmed", ""},
		{`{"error":"disk full"}`, http.StatusInternalServerError, "", "disk full"},
	} {
		engine := gin.New()
		RegisterOperations(engine.Group("/api"), &config.App{
			ImageService:    docker.NewImageService(&pullDocker{stream: tt.stream}, cache.New()),
			RegistryService: docker.NewRegistryService(filerepo.New()),
		})
		rec := httptest.NewRecorder()
		engine.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/images/pull", strings.NewReader(`{"name":"app"}`)))
		var result map[string]string
		if err := json.Unmarshal(rec.Body.Bytes(), &result); err != nil {
			t.Fatal(err)
		}
		gotSuccess := result["status"] == "success"
		wantSuccess := tt.status == http.StatusOK
		if rec.Code != tt.status || gotSuccess != wantSuccess || result["code"] != tt.code || !strings.Contains(result["error"], tt.detail) {
			t.Errorf("stream=%s got %d %v", tt.stream, rec.Code, result)
		}
	}
}
