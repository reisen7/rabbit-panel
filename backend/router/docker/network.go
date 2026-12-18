package docker

import (
	"encoding/json"
	"io"
	"net/http"

	"github.com/docker/docker/api/types"
	"github.com/docker/docker/api/types/network"
	"github.com/gin-gonic/gin"

	model "rabbit-panel/model/docker"
)

func (r *handlers) handleNetworksList(c *gin.Context) {
	networks, err := r.app.NetworkService.ListNetworks(c.Request.Context())
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, networks)
}

func (r *handlers) handleNetworksCreate(c *gin.Context) {
	var reqBody struct {
		Name     string `json:"name"`
		Driver   string `json:"driver"`
		Subnet   string `json:"subnet"`
		Gateway  string `json:"gateway"`
		Internal bool   `json:"internal"`
	}
	if err := c.ShouldBindJSON(&reqBody); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "请求参数错误"})
		return
	}

	if reqBody.Name == "" {
		c.JSON(http.StatusBadRequest, gin.H{"error": "网络名称不能为空"})
		return
	}
	if reqBody.Driver == "" {
		reqBody.Driver = "bridge"
	}

	ipamConfig := []network.IPAMConfig{}
	if reqBody.Subnet != "" {
		cfg := network.IPAMConfig{Subnet: reqBody.Subnet}
		if reqBody.Gateway != "" {
			cfg.Gateway = reqBody.Gateway
		}
		ipamConfig = append(ipamConfig, cfg)
	}

	opts := types.NetworkCreate{Driver: reqBody.Driver, Internal: reqBody.Internal}
	if len(ipamConfig) > 0 {
		opts.IPAM = &network.IPAM{Config: ipamConfig}
	}

	_, err := r.app.DockerRepo.NetworkCreate(c.Request.Context(), reqBody.Name, opts)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"status": "success"})
}

func (r *handlers) handleNetworksRemove(c *gin.Context) {
	var reqBody struct {
		ID string `json:"id"`
	}
	if err := c.ShouldBindJSON(&reqBody); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "请求参数错误"})
		return
	}

	err := r.app.NetworkService.RemoveNetwork(c.Request.Context(), reqBody.ID)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"status": "success"})
}

func (r *handlers) handleNetworksInspect(c *gin.Context) {
	id := c.Query("id")
	net, err := r.app.NetworkService.InspectNetwork(c.Request.Context(), id)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, net)
}

func (r *handlers) handleNetworksConnect(c *gin.Context) {
	var reqBody struct {
		NetworkID   string `json:"network_id"`
		ContainerID string `json:"container_id"`
	}
	if err := c.ShouldBindJSON(&reqBody); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "请求参数错误"})
		return
	}

	err := r.app.NetworkService.ConnectNetwork(c.Request.Context(), reqBody.NetworkID, reqBody.ContainerID)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"status": "success"})
}

func (r *handlers) handleNetworksDisconnect(c *gin.Context) {
	var reqBody struct {
		NetworkID   string `json:"network_id"`
		ContainerID string `json:"container_id"`
		Force       bool   `json:"force"`
	}
	if err := c.ShouldBindJSON(&reqBody); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "请求参数错误"})
		return
	}

	err := r.app.NetworkService.DisconnectNetwork(c.Request.Context(), reqBody.NetworkID, reqBody.ContainerID, reqBody.Force)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"status": "success"})
}

func (r *handlers) handleNetworksPrune(c *gin.Context) {
	var req *model.NetworkPruneRequest
	decoder := json.NewDecoder(http.MaxBytesReader(c.Writer, c.Request.Body, 1024))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&req); err != nil || req == nil || decoder.Decode(new(any)) != io.EOF {
		c.JSON(http.StatusBadRequest, gin.H{"error": "清理参数无效，请刷新页面后重试"})
		return
	}
	result, err := r.app.NetworkService.PruneNetworks(c.Request.Context())
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, result)
}
