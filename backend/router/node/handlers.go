package node

import (
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"

	model "rabbit-panel/model/node"
	nodes "rabbit-panel/service/node"
	"rabbit-panel/service/notify"
)

func (r *handlers) handleNodesList(c *gin.Context) {
	nodes := r.app.NodeService.GetAllNodes()
	c.JSON(http.StatusOK, nodes)
}

// handleNodeDelete DELETE /api/nodes?id=
// 从节点列表移除一个节点。在线 Worker 被删除后会在下一次心跳时自动重新注册。
func (r *handlers) handleNodeDelete(c *gin.Context) {
	id := c.Query("id")
	if id == "" {
		c.JSON(http.StatusBadRequest, gin.H{"error": "id 不能为空"})
		return
	}
	node, ok := r.app.NodeService.GetNode(id)
	if !ok {
		c.JSON(http.StatusNotFound, gin.H{"error": "节点不存在"})
		return
	}
	if node.Mode == model.ModeMaster {
		c.JSON(http.StatusBadRequest, gin.H{"error": "不能删除主节点"})
		return
	}
	r.app.NodeService.RemoveNode(id)
	c.JSON(http.StatusOK, gin.H{"message": "已删除"})
}

func (r *handlers) handleNodeRegister(c *gin.Context) {
	var node model.NodeInfo
	if err := c.ShouldBindJSON(&node); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "请求参数错误"})
		return
	}
	// 注册端点仅凭 NODE_SECRET 认证，必须校验自报字段：
	// 地址决定代理转发目标，ID 进入后续所有节点操作。
	if err := nodes.ValidateNodeID(node.ID); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	if err := nodes.ValidateNodeAddress(node.Address); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	// 校验已认证的 X-Node-ID 与请求体节点 ID 一致，并禁止覆盖主节点自身条目。
	if authNodeID := c.GetString("node_id"); authNodeID != "" && node.ID != authNodeID {
		c.JSON(http.StatusForbidden, gin.H{"error": "节点认证身份与注册节点 ID 不一致"})
		return
	}
	if node.ID == r.app.NodeService.LocalNodeID() || strings.EqualFold(node.ID, "master") {
		c.JSON(http.StatusForbidden, gin.H{"error": "不允许注册为主节点 ID"})
		return
	}
	// 注册通道只用于 Worker 加入集群，不允许自称 Master 混淆拓扑。
	node.Mode = model.ModeWorker
	r.app.NodeService.RegisterNode(&node)
	c.JSON(http.StatusOK, gin.H{"status": "success"})
}

func (r *handlers) handleNodeHeartbeat(c *gin.Context) {
	var reqBody struct {
		NodeID     string  `json:"node_id"`
		CPU        float64 `json:"cpu"`
		Memory     float64 `json:"memory"`
		Disk       float64 `json:"disk"`
		Containers int     `json:"containers"`
	}
	if err := c.ShouldBindJSON(&reqBody); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "请求参数错误"})
		return
	}
	if authNodeID := c.GetString("node_id"); authNodeID != "" && reqBody.NodeID != authNodeID {
		c.JSON(http.StatusForbidden, gin.H{"error": "节点认证身份与心跳节点 ID 不一致"})
		return
	}
	if reqBody.NodeID == r.app.NodeService.LocalNodeID() || strings.EqualFold(reqBody.NodeID, "master") {
		c.JSON(http.StatusForbidden, gin.H{"error": "不允许伪造主节点心跳"})
		return
	}
	if !r.app.NodeService.UpdateHeartbeat(reqBody.NodeID, model.SystemStats{
		CPU:    reqBody.CPU,
		Memory: reqBody.Memory,
		Disk:   reqBody.Disk,
	}, reqBody.Containers) {
		c.JSON(http.StatusNotFound, gin.H{"error": "节点未注册，请重新注册"})
		return
	}
	c.JSON(http.StatusOK, gin.H{"status": "success"})
}

func (r *handlers) handleNodeEvent(c *gin.Context) {
	var ev notify.ContainerAlertEvent
	if err := c.ShouldBindJSON(&ev); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "请求参数错误"})
		return
	}
	authNodeID := c.GetString("node_id")
	if authNodeID != "" {
		if ev.NodeID != "" && ev.NodeID != authNodeID {
			c.JSON(http.StatusForbidden, gin.H{"error": "节点认证身份与事件节点 ID 不一致"})
			return
		}
		ev.NodeID = authNodeID
	}
	if ev.NodeID == r.app.NodeService.LocalNodeID() || strings.EqualFold(ev.NodeID, "master") {
		c.JSON(http.StatusForbidden, gin.H{"error": "不允许伪造主节点容器事件"})
		return
	}
	if r.app.NodeService != nil {
		if node, ok := r.app.NodeService.GetNode(ev.NodeID); ok && node != nil && node.Name != "" {
			ev.NodeName = node.Name
		}
	}
	if r.app.NotifyService != nil {
		r.app.NotifyService.HandleEvent(c.Request.Context(), ev)
	}
	c.JSON(http.StatusOK, gin.H{"status": "success"})
}

func (r *handlers) handleContainerSchedule(c *gin.Context) {
	var reqBody model.ScheduleRequest
	if err := c.ShouldBindJSON(&reqBody); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "请求参数错误"})
		return
	}
	resp, err := r.app.Scheduler.ScheduleContainer(c.Request.Context(), &reqBody)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, resp)
}

func (r *handlers) handleAllContainers(c *gin.Context) {
	containers, err := r.app.ContainerService.ListContainers(c.Request.Context())
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, containers)
}
