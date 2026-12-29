package system

import (
	"github.com/gin-gonic/gin"

	"rabbit-panel/config"
)

type handlers struct{ app *config.App }

func RegisterPublic(api *gin.Engine, app *config.App) {
	r := handlers{app: app}
	api.GET("/api/health", r.handleHealth)
}

func RegisterRead(api *gin.RouterGroup, app *config.App) {
	r := handlers{app: app}
	api.GET("/system/stats", r.handleSystemStats)
	api.GET("/system/stats/history", r.handleSystemStatsHistory)
}

func RegisterFallback(engine *gin.Engine, app *config.App) {
	r := handlers{app: app}
	engine.NoRoute(r.handleNoRoute)
}
