package update

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"

	filerepo "rabbit-panel/repository/file"
	updates "rabbit-panel/service/update"
)

func TestRegister_DisabledCheckReturnsCurrentBuild(t *testing.T) {
	gin.SetMode(gin.TestMode)
	t.Chdir(t.TempDir())
	t.Setenv("RABBIT_UPDATE_DIR", t.TempDir())
	t.Setenv("RABBIT_UPDATE_CHECK_DISABLED", "true")
	engine := gin.New()
	Register(engine.Group("/api"), updates.New(filerepo.New(), updates.BuildInfo{Version: "v1.2.3"}, ""))
	rec := httptest.NewRecorder()
	engine.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/system/update/check", nil))
	var result updates.CheckResult
	if err := json.Unmarshal(rec.Body.Bytes(), &result); err != nil || rec.Code != http.StatusOK || result.CurrentVersion != "v1.2.3" || result.CanUpdate {
		t.Fatalf("unexpected update check: %d %s", rec.Code, rec.Body)
	}
}
