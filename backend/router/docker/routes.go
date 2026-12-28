package docker

import (
	"github.com/gin-gonic/gin"

	"rabbit-panel/config"
)

type handlers struct{ app *config.App }

func RegisterResources(api *gin.RouterGroup, app *config.App) {
	r := handlers{app: app}
	api.GET("/networks", r.handleNetworksList)
	api.POST("/networks/create", r.handleNetworksCreate)
	api.POST("/networks/remove", r.handleNetworksRemove)
	api.GET("/networks/inspect", r.handleNetworksInspect)
	api.POST("/networks/connect", r.handleNetworksConnect)
	api.POST("/networks/disconnect", r.handleNetworksDisconnect)
	api.POST("/networks/prune", r.handleNetworksPrune)
	api.GET("/volumes", r.handleVolumesList)
	api.POST("/volumes/create", r.handleVolumesCreate)
	api.POST("/volumes/remove", r.handleVolumesRemove)
	api.POST("/volumes/prune", r.handleVolumesPrune)
	api.GET("/docker/disk-usage", r.handleDiskUsage)
	api.POST("/docker/build-cache/prune", r.handleBuildCachePrune)
}

func RegisterRegistries(api *gin.RouterGroup, app *config.App) {
	r := handlers{app: app}
	api.GET("/registries", r.handleRegistriesList)
	api.POST("/registries/create", r.handleRegistriesCreate)
	api.POST("/registries/remove", r.handleRegistriesRemove)
	api.POST("/registries/test", r.handleRegistriesTest)
}

func RegisterDaemon(api *gin.RouterGroup, app *config.App) {
	r := handlers{app: app}
	api.GET("/docker/info", r.handleDockerInfo)
	api.GET("/docker/config", r.handleDockerConfigGet)
	api.POST("/docker/config/update", r.handleDockerConfigUpdate)
	api.POST("/docker/restart", r.handleDockerRestart)
}
