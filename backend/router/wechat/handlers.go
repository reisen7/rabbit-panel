package wechat

import (
	"net/http"

	"github.com/gin-gonic/gin"

	"rabbit-panel/router/respond"
)

func (r *handlers) handleWeChatStatus(c *gin.Context) {
	if r.service == nil {
		respond.Error(c, http.StatusNotFound, "微信通道只在主节点可用")
		return
	}
	c.JSON(http.StatusOK, r.service.Status())
}

func (r *handlers) handleWeChatQRCode(c *gin.Context) {
	if r.service == nil {
		respond.Error(c, http.StatusNotFound, "微信通道只在主节点可用")
		return
	}
	qr, err := r.service.StartQR(c.Request.Context())
	if err != nil {
		respond.Error(c, http.StatusBadRequest, err.Error())
		return
	}
	c.JSON(http.StatusOK, qr)
}

func (r *handlers) handleWeChatQRStatus(c *gin.Context) {
	if r.service == nil {
		respond.Error(c, http.StatusNotFound, "微信通道只在主节点可用")
		return
	}
	c.JSON(http.StatusOK, r.service.QR())
}

func (r *handlers) handleWeChatVerify(c *gin.Context) {
	if r.service == nil {
		respond.Error(c, http.StatusNotFound, "微信通道只在主节点可用")
		return
	}
	var req struct {
		Code string `json:"code"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		respond.Error(c, http.StatusBadRequest, "请求参数错误")
		return
	}
	if err := r.service.SubmitVerify(req.Code); err != nil {
		respond.Error(c, http.StatusBadRequest, err.Error())
		return
	}
	respond.OK(c)
}

func (r *handlers) handleWeChatUnbind(c *gin.Context) {
	if r.service == nil {
		respond.Error(c, http.StatusNotFound, "微信通道只在主节点可用")
		return
	}
	if err := r.service.Unbind(); err != nil {
		respond.Error(c, http.StatusInternalServerError, err.Error())
		return
	}
	respond.OK(c)
}
