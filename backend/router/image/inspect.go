package image

import (
	"context"
	"net/http"
	"strings"
	"time"

	"github.com/docker/docker/client"
	"github.com/docker/docker/errdefs"
	"github.com/gin-gonic/gin"

	"rabbit-panel/router/respond"
)

func (r *handlers) handleImageInspect(c *gin.Context) {
	id := strings.TrimSpace(c.Query("id"))
	if id == "" {
		respond.Error(c, http.StatusBadRequest, "镜像名称或 ID 不能为空")
		return
	}

	ctx, cancel := context.WithTimeout(c.Request.Context(), 10*time.Second)
	defer cancel()

	detail, err := r.app.ImageService.InspectImage(ctx, id)
	if err != nil {
		if client.IsErrNotFound(err) || errdefs.IsNotFound(err) {
			respond.Error(c, http.StatusNotFound, err.Error())
			return
		}
		respond.Error(c, http.StatusInternalServerError, err.Error())
		return
	}
	c.JSON(http.StatusOK, detail)
}
