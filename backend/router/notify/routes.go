package notify

import (
	"github.com/gin-gonic/gin"

	"rabbit-panel/service/notify"
)

type handlers struct{ service *notify.Service }

func Register(api *gin.RouterGroup, svc *notify.Service) {
	r := handlers{service: svc}
	api.GET("/settings/notify", r.handleNotifySettings)
	api.POST("/settings/notify", r.handleNotifySettings)
	api.POST("/settings/notify/test", r.handleNotifyTest)
	api.GET("/settings/notify/history", r.handleNotifyHistory)
	api.DELETE("/settings/notify/history", r.handleNotifyHistoryClear)
}
