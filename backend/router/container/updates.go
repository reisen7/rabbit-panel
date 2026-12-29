package container

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/docker/docker/api/types"
	"github.com/docker/docker/client"
	"github.com/docker/docker/errdefs"
	"github.com/gin-gonic/gin"

	model "rabbit-panel/model/container"
	"rabbit-panel/router/respond"
	containers "rabbit-panel/service/container"
)

const containerUpgradePullTimeout = 5 * time.Minute

func (r *handlers) handleContainerUpdatesCheck(c *gin.Context) {
	c.Header("Cache-Control", "private, no-store")
	refresh := c.Query("refresh") == "true"
	response, err := r.app.ContainerService.CheckContainerUpdates(
		c.Request.Context(),
		r.app.RegistryService,
		c.Query("id"),
		refresh,
	)
	if err != nil {
		if errors.Is(err, containers.ErrContainerNotFound) {
			respond.Error(c, http.StatusNotFound, err.Error())
			return
		}
		respond.Error(c, http.StatusInternalServerError, err.Error())
		return
	}
	c.JSON(http.StatusOK, response)
}

type containerUpgradeRequest struct {
	ContainerID      string                 `json:"container_id"`
	RecreationChecks model.RecreationChecks `json:"recreation_checks"`
}

func (r *handlers) handleContainerUpgrade(c *gin.Context) {
	var req containerUpgradeRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		respond.Error(c, http.StatusBadRequest, "请求参数错误")
		return
	}
	containerID := strings.TrimSpace(req.ContainerID)
	if containerID == "" {
		respond.Error(c, http.StatusBadRequest, "容器 ID 不能为空")
		return
	}
	if err := req.RecreationChecks.Validate(); err != nil {
		respond.Error(c, http.StatusBadRequest, err.Error())
		return
	}

	ctx := c.Request.Context()
	info, err := r.app.ContainerService.InspectContainer(ctx, containerID)
	if err != nil {
		if errdefs.IsNotFound(err) || client.IsErrNotFound(err) {
			respond.Error(c, http.StatusNotFound, err.Error())
			return
		}
		respond.Error(c, http.StatusInternalServerError, err.Error())
		return
	}
	if containers.IsPanel(info) {
		c.JSON(http.StatusConflict, gin.H{
			"code":  "panel_container_protected",
			"error": containers.ErrPanelContainerProtected.Error(),
		})
		return
	}
	if info.Config == nil {
		respond.Error(c, http.StatusBadRequest, "容器镜像不能为空")
		return
	}
	imageRef := info.Config.Image
	if err := containers.ValidateUpgradeImageRef(imageRef); err != nil {
		respond.Error(c, http.StatusBadRequest, err.Error())
		return
	}
	currentImg, _, err := r.app.DockerRepo.ImageInspectWithRaw(ctx, info.Image)
	if err != nil {
		respond.Error(c, http.StatusInternalServerError, err.Error())
		return
	}
	if !containers.HasMatchingRepoDigest(currentImg.RepoDigests, imageRef) {
		respond.Error(c, http.StatusBadRequest, "本地构建或无远程来源摘要的镜像不支持在线升级")
		return
	}
	if r.app.ImageService == nil {
		respond.Error(c, http.StatusInternalServerError, "镜像服务不可用")
		return
	}

	pullOptions := types.ImagePullOptions{}
	if r.app.RegistryService != nil {
		pullOptions = r.app.RegistryService.PullOptions(imageRef)
	}
	pullCtx, cancelPull := context.WithTimeout(ctx, containerUpgradePullTimeout)
	pulledDigest, err := r.app.ImageService.PullImageWithDigest(pullCtx, imageRef, pullOptions)
	cancelPull()
	if err != nil {
		respond.Error(c, http.StatusInternalServerError, err.Error())
		return
	}

	inspectRef := imageRef
	if pulledDigest != "" {
		digestRef, ok := containers.DigestReference(imageRef, pulledDigest)
		if !ok {
			respond.Error(c, http.StatusInternalServerError, "拉取镜像摘要无效")
			return
		}
		inspectRef = digestRef
	}
	pulled, _, err := r.app.DockerRepo.ImageInspectWithRaw(ctx, inspectRef)
	if err != nil {
		respond.Error(c, http.StatusInternalServerError, err.Error())
		return
	}
	if pulled.ID == "" {
		respond.Error(c, http.StatusInternalServerError, "拉取镜像缺少镜像 ID")
		return
	}
	if pulledDigest == "" && !containers.HasMatchingRepoDigest(pulled.RepoDigests, imageRef) {
		respond.Error(c, http.StatusInternalServerError, "拉取镜像与目标仓库摘要不匹配")
		return
	}
	if pulled.ID == info.Image {
		r.app.ContainerService.InvalidateImageUpdateCache(imageRef)
		c.JSON(http.StatusOK, gin.H{
			"status":      "up_to_date",
			"containerId": info.ID,
			"recreated":   false,
			"updated":     false,
		})
		return
	}

	result, err := r.app.ContainerService.UpgradeContainer(ctx, info.ID, imageRef, pulled.ID, req.RecreationChecks, r.markExpectedStop)
	if err != nil {
		respond.Error(c, http.StatusConflict, err.Error())
		return
	}
	r.app.ContainerService.InvalidateImageUpdateCache(imageRef)
	c.JSON(http.StatusOK, gin.H{
		"status":      "success",
		"containerId": result.ContainerID,
		"recreated":   result.Recreated,
		"updated":     true,
		"warning":     result.Warning,
	})
}
