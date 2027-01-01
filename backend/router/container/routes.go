package container

import (
	"github.com/gin-gonic/gin"

	"rabbit-panel/config"
)

type handlers struct {
	app                *config.App
	markExpectedStopFn func(string)
}

func RegisterRead(api *gin.RouterGroup, app *config.App) {
	r := handlers{app: app}
	api.GET("/containers", r.handleContainersList)
	api.GET("/containers/ports", r.handlePortsList)
	api.GET("/containers/updates", r.handleContainerUpdatesCheck)
	api.GET("/containers/logs", r.handleContainerLogs)
	api.GET("/containers/stats", r.handleContainerStats)
	api.GET("/containers/top", r.handleContainersTop)
	api.GET("/containers/processes", r.handleContainerProcesses)
	api.GET("/containers/audit", r.handleContainersAudit)
	api.GET("/containers/files", r.handleContainerFilesList)
	api.GET("/containers/files/download", r.handleContainerFileDownload)
	api.GET("/containers/files/read", r.handleContainerFileRead)
}

func RegisterOperations(api *gin.RouterGroup, app *config.App) {
	r := handlers{app: app}
	api.POST("/containers/action", r.handleContainerAction)
	api.POST("/containers/run", r.handleContainerRun)
	api.POST("/containers/run/stream", r.handleContainerRunStream)
	api.POST("/containers/run/raw", r.handleContainerRunRaw)
	api.POST("/containers/exec", r.handleContainerExec)
	api.GET("/containers/inspect", r.handleContainerInspect)
	api.POST("/containers/config", r.handleContainerConfig)
	api.POST("/containers/update", r.handleContainerUpdate)
	api.POST("/containers/rename", r.handleContainerRename)
	api.POST("/containers/recreate", r.handleContainerRecreate)
	api.POST("/containers/upgrade", r.handleContainerUpgrade)
	api.POST("/containers/prune", r.handleContainersPrune)
	api.POST("/containers/files/mkdir", r.handleContainerFileMkdir)
	api.POST("/containers/files/delete", r.handleContainerFileDelete)
	api.POST("/containers/files/upload", r.handleContainerFileUpload)
	api.POST("/containers/files/write", r.handleContainerFileWrite)
	api.GET("/containers/terminal", r.handleContainerTerminalWS)
}
