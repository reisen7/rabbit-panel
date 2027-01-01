package auth

import (
	"net/http"
	"strings"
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
	// Set this before rate limiting and JWT checks, including 429 and 401 responses.
	engine.Use(func(c *gin.Context) {
		if strings.HasPrefix(c.Request.URL.Path, "/api/auth/totp/") {
			c.Header("Cache-Control", "no-store")
			c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, 16<<10)
			if app.TOTPService == nil {
				c.AbortWithStatusJSON(http.StatusServiceUnavailable, gin.H{"error": "两步验证服务暂不可用"})
				return
			}
		}
		c.Next()
	})
	engine.GET("/api/auth/captcha", middleware.RateLimitMiddlewareWithContext(app.Context(), 30, time.Minute), r.handleCaptcha)
	// 并发校验锁 + 连续输错 3 次出验证码已防撞库；放宽每分钟阈值，避免正常输错后填对验证码仍被 429 拦截。
	engine.POST("/api/auth/login", middleware.RateLimitMiddlewareWithContext(app.Context(), 15, time.Minute), r.handleLogin)
	engine.POST("/api/auth/totp/verify-login", middleware.RateLimitMiddlewareWithContext(app.Context(), 15, time.Minute), r.handleVerifyLogin)
}

func RegisterAccount(api *gin.RouterGroup, app *config.App) {
	r := handlers{app: app}
	api.POST("/auth/change-password", r.handleChangePassword)
	api.POST("/auth/logout", r.handleLogout)
	api.GET("/auth/me", r.handleGetCurrentUser)
	totp := api.Group("/auth/totp")
	totp.GET("/status", r.handleTOTPStatus)
	totp.POST("/setup", r.handleTOTPSetup)
	totp.POST("/enable", r.handleTOTPEnable)
	totp.POST("/disable", r.handleTOTPDisable)
	totp.POST("/recovery-codes", r.handleRecoveryCodes)
}
