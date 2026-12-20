package respond

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"
)

func TestError(t *testing.T) {
	gin.SetMode(gin.TestMode)
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	Error(c, http.StatusBadRequest, "bad")
	if w.Code != 400 || w.Body.String() != `{"error":"bad"}` {
		t.Fatalf("status=%d body=%q", w.Code, w.Body.String())
	}
}
func TestOK(t *testing.T) {
	gin.SetMode(gin.TestMode)
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	OK(c)
	if w.Code != 200 || w.Body.String() != `{"status":"success"}` {
		t.Fatalf("status=%d body=%q", w.Code, w.Body.String())
	}
}
