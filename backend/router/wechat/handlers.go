package wechat

import (
	"net/http"

	"github.com/gin-gonic/gin"
)

func (r *handlers) handleWeChatStatus(c *gin.Context) {
	if r.service == nil {
		c.JSON(http.StatusNotFound, gin.H{"error": "微信通道只在主节点可用"})
		return
	}
	c.JSON(http.StatusOK, r.service.Status())
}

func (r *handlers) handleWeChatQRCode(c *gin.Context) {
	if r.service == nil {
		c.JSON(http.StatusNotFound, gin.H{"error": "微信通道只在主节点可用"})
		return
	}
	qr, err := r.service.StartQR(c.Request.Context())
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, qr)
}

func (r *handlers) handleWeChatQRStatus(c *gin.Context) {
	if r.service == nil {
		c.JSON(http.StatusNotFound, gin.H{"error": "微信通道只在主节点可用"})
		return
	}
	c.JSON(http.StatusOK, r.service.QR())
}

func (r *handlers) handleWeChatVerify(c *gin.Context) {
	if r.service == nil {
		c.JSON(http.StatusNotFound, gin.H{"error": "微信通道只在主节点可用"})
		return
	}
	var req struct {
		Code string `json:"code"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "请求参数错误"})
		return
	}
	if err := r.service.SubmitVerify(req.Code); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"status": "success"})
}

func (r *handlers) handleWeChatUnbind(c *gin.Context) {
	if r.service == nil {
		c.JSON(http.StatusNotFound, gin.H{"error": "微信通道只在主节点可用"})
		return
	}
	if err := r.service.Unbind(); err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"status": "success"})
}
