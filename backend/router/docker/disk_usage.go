package docker

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"time"

	"github.com/gin-gonic/gin"

	model "rabbit-panel/model/docker"
	"rabbit-panel/router/respond"
	dockerservice "rabbit-panel/service/docker"
)

func (r *handlers) handleDiskUsage(c *gin.Context) {
	ctx, cancel := context.WithTimeout(c.Request.Context(), 15*time.Second)
	defer cancel()

	summary, err := dockerservice.GetDiskUsage(ctx, r.app.DockerRepo)
	if err != nil {
		respond.Error(c, http.StatusInternalServerError, err.Error())
		return
	}
	c.JSON(http.StatusOK, summary)
}

func (r *handlers) handleBuildCachePrune(c *gin.Context) {
	var req *model.BuildCachePruneRequest
	decoder := json.NewDecoder(http.MaxBytesReader(c.Writer, c.Request.Body, 1024))
	decoder.DisallowUnknownFields()
	err := decoder.Decode(&req)
	if errors.Is(err, io.EOF) {
		req = &model.BuildCachePruneRequest{}
	} else if err != nil || req == nil {
		respond.Error(c, http.StatusBadRequest, "清理参数无效，请刷新页面后重试")
		return
	} else if decoder.Decode(new(any)) != io.EOF {
		respond.Error(c, http.StatusBadRequest, "清理参数无效，请刷新页面后重试")
		return
	}

	ctx, cancel := context.WithTimeout(c.Request.Context(), 60*time.Second)
	defer cancel()

	report, err := dockerservice.PruneBuildCache(ctx, r.app.DockerRepo, req.All)
	if err != nil {
		respond.Error(c, http.StatusInternalServerError, err.Error())
		return
	}
	c.JSON(http.StatusOK, report)
}
