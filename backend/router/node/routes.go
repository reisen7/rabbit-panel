package node

import (
	"github.com/gin-gonic/gin"

	"rabbit-panel/config"
)

type handlers struct{ app *config.App }

func RegisterWorkerAPI(api *gin.RouterGroup, app *config.App) {
	r := handlers{app: app}
	api.POST("/nodes/register", r.handleNodeRegister)
	api.POST("/nodes/heartbeat", r.handleNodeHeartbeat)
	api.POST("/nodes/events", r.handleNodeEvent)
}

func RegisterManagement(api *gin.RouterGroup, app *config.App) {
	r := handlers{app: app}
	api.GET("/nodes", r.handleNodesList)
	api.DELETE("/nodes", r.handleNodeDelete)
	api.POST("/containers/schedule", r.handleContainerSchedule)
	api.GET("/containers/all", r.handleAllContainers)
	api.GET("/containers/all/ports", r.handleAllPorts)
}
