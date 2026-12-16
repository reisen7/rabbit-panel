package wechat

import (
	"github.com/gin-gonic/gin"

	"rabbit-panel/service/wechat"
)

type handlers struct{ service *wechat.Service }

func Register(api *gin.RouterGroup, svc *wechat.Service) {
	r := handlers{service: svc}
	api.GET("/channels/wechat", r.handleWeChatStatus)
	api.POST("/channels/wechat/qrcode", r.handleWeChatQRCode)
	api.GET("/channels/wechat/qrcode/status", r.handleWeChatQRStatus)
	api.POST("/channels/wechat/verify", r.handleWeChatVerify)
	api.DELETE("/channels/wechat", r.handleWeChatUnbind)
}
