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
	// 并发校验锁 + 连续输错 3 次出验证码已防撞库；放宽每分钟阈值，避免正常输错后填对验证码仍被 429 拦截。
	engine.POST("/api/auth/login", middleware.RateLimitMiddlewareWithContext(app.Context(), 15, time.Minute), r.handleLogin)
}

func RegisterAccount(api *gin.RouterGroup, app *config.App) {
	r := handlers{app: app}
	api.POST("/auth/change-password", r.handleChangePassword)
	api.POST("/auth/logout", r.handleLogout)
	api.GET("/auth/me", r.handleGetCurrentUser)
}
