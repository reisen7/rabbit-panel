package image

import (
	"github.com/gin-gonic/gin"

	"rabbit-panel/config"
)

type handlers struct{ app *config.App }

func RegisterRead(api *gin.RouterGroup, app *config.App) {
	r := handlers{app: app}
	api.GET("/images", r.handleImagesList)
	api.GET("/images/inspect", r.handleImageInspect)
}

func RegisterOperations(api *gin.RouterGroup, app *config.App) {
	r := handlers{app: app}
	api.POST("/images/build", r.handleImagesBuild)
	api.POST("/images/pull", r.handleImagesPull)
	api.POST("/images/remove", r.handleImagesRemove)
	api.POST("/images/prune", r.handleImagesPrune)
	api.POST("/images/export", r.handleImagesExport)
	api.POST("/images/import", r.handleImagesImport)
}

func RegisterFavorites(api *gin.RouterGroup, app *config.App) {
	r := handlers{app: app}
	api.GET("/image-favorites", r.handleImageFavoritesList)
	api.POST("/image-favorites", r.handleImageFavoriteUpsert)
	api.DELETE("/image-favorites", r.handleImageFavoriteDelete)
}
