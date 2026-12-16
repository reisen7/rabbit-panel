package auth

import (
	"time"

	"github.com/gin-gonic/gin"

	"rabbit-panel/config"
	"rabbit-panel/middleware"
)

type handlers struct {
	app      *config.App
	attempts loginAttempts
}

func RegisterPublic(engine *gin.Engine, app *config.App) {
	r := handlers{app: app}
	engine.GET("/api/auth/captcha", middleware.RateLimitMiddlewareWithContext(app.Context(), 30, time.Minute), r.handleCaptcha)
	engine.POST("/api/auth/login", middleware.RateLimitMiddlewareWithContext(app.Context(), 5, time.Minute), r.handleLogin)
}

func RegisterAccount(api *gin.RouterGroup, app *config.App) {
	r := handlers{app: app}
	api.POST("/auth/change-password", r.handleChangePassword)
	api.POST("/auth/logout", r.handleLogout)
	api.GET("/auth/me", r.handleGetCurrentUser)
}
