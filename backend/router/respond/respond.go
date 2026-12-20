package respond

import (
	"net/http"

	"github.com/gin-gonic/gin"
)

type ErrorBody struct {
	Error string `json:"error"`
}
type StatusBody struct {
	Status string `json:"status"`
}

// Error preserves the stable {"error": ...} envelope for frontend and Worker compatibility.
func Error(c *gin.Context, status int, message string) { c.JSON(status, ErrorBody{Error: message}) }

// OK preserves the stable {"status":"success"} envelope for frontend and Worker compatibility.
func OK(c *gin.Context) { c.JSON(http.StatusOK, StatusBody{Status: "success"}) }
