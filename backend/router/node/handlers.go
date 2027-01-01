package node

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/gin-gonic/gin"

	"rabbit-panel/middleware"
	containermodel "rabbit-panel/model/container"
	model "rabbit-panel/model/node"
	"rabbit-panel/router/respond"
	nodes "rabbit-panel/service/node"
	"rabbit-panel/service/notify"
)

type containerWithNode struct {
	containermodel.ContainerInfo
	NodeID   string `json:"node_id"`
	NodeName string `json:"node_name"`
}

type containerNodeMetadata struct {
	NodeID         string `json:"node_id"`
	NodeName       string `json:"node_name"`
	Mode           string `json:"mode"`
	Status         string `json:"status"`
	DockerHealthy  bool   `json:"docker_healthy"`
	DockerError    string `json:"docker_error"`
	Error          string `json:"error"`
	ContainerCount int    `json:"container_count"`
}

func (r *handlers) handleNodesList(c *gin.Context) {
	nodes := r.app.NodeService.GetAllNodes()
	c.JSON(http.StatusOK, nodes)
}

// handleNodeDelete DELETE /api/nodes?id=
// 从节点列表移除一个节点。在线 Worker 被删除后会在下一次心跳时自动重新注册。
func (r *handlers) handleNodeDelete(c *gin.Context) {
	id := c.Query("id")
	if id == "" {
		respond.Error(c, http.StatusBadRequest, "id 不能为空")
		return
	}
	node, ok := r.app.NodeService.GetNode(id)
	if !ok {
		respond.Error(c, http.StatusNotFound, "节点不存在")
		return
	}
	if node.Mode == model.ModeMaster {
		respond.Error(c, http.StatusBadRequest, "不能删除主节点")
		return
	}
	r.app.NodeService.RemoveNode(id)
	if r.app.Mode != model.ModeWorker && r.app.NotifyService != nil {
		r.app.NotifyService.ForgetNode(id)
	}
	c.JSON(http.StatusOK, gin.H{"message": "已删除"})
}

func (r *handlers) handleNodeRegister(c *gin.Context) {
	var node model.NodeInfo
	if err := c.ShouldBindJSON(&node); err != nil {
		respond.Error(c, http.StatusBadRequest, "请求参数错误")
		return
	}
	// 注册端点仅凭 NODE_SECRET 认证，必须校验自报字段：
	// 地址决定代理转发目标，ID 进入后续所有节点操作。
	if err := nodes.ValidateNodeID(node.ID); err != nil {
		respond.Error(c, http.StatusBadRequest, err.Error())
		return
	}
	if err := nodes.ValidateNodeAddress(node.Address); err != nil {
		respond.Error(c, http.StatusBadRequest, err.Error())
		return
	}
	// 校验已认证的 X-Node-ID 与请求体节点 ID 一致，并禁止覆盖主节点自身条目。
	if authNodeID := c.GetString("node_id"); authNodeID != "" && node.ID != authNodeID {
		respond.Error(c, http.StatusForbidden, "节点认证身份与注册节点 ID 不一致")
		return
	}
	if node.ID == r.app.NodeService.LocalNodeID() || strings.EqualFold(node.ID, "master") {
		respond.Error(c, http.StatusForbidden, "不允许注册为主节点 ID")
		return
	}
	// 注册通道只用于 Worker 加入集群，不允许自称 Master 混淆拓扑。
	node.Mode = model.ModeWorker
	r.app.NodeService.RegisterNode(&node)
	respond.OK(c)
}

func (r *handlers) handleNodeHeartbeat(c *gin.Context) {
	var reqBody model.Heartbeat
	if err := c.ShouldBindJSON(&reqBody); err != nil {
		respond.Error(c, http.StatusBadRequest, "请求参数错误")
		return
	}
	if authNodeID := c.GetString("node_id"); authNodeID != "" && reqBody.NodeID != authNodeID {
		respond.Error(c, http.StatusForbidden, "节点认证身份与心跳节点 ID 不一致")
		return
	}
	if reqBody.NodeID == r.app.NodeService.LocalNodeID() || strings.EqualFold(reqBody.NodeID, "master") {
		respond.Error(c, http.StatusForbidden, "不允许伪造主节点心跳")
		return
	}
	if !r.app.NodeService.UpdateHeartbeatWithHealth(reqBody) {
		respond.Error(c, http.StatusNotFound, "节点未注册，请重新注册")
		return
	}
	if r.app.Mode != model.ModeWorker && r.app.NotifyService != nil {
		r.app.NodeService.ObserveWorker(reqBody.NodeID, func(worker model.NodeInfo) {
			r.app.NotifyService.HandleNodeStatusAsync(worker.ID, worker.Name, true, worker.LastSeen)
			if worker.IsDockerHealthy() {
				r.app.NotifyService.HandleHostMetricsAsync(notify.HostMetricSnapshot{
					NodeID: worker.ID, NodeName: worker.Name, Timestamp: worker.LastSeen,
					CPU: worker.CPU, Memory: worker.Memory, Disk: worker.Disk,
				})
			}
		})
	}
	respond.OK(c)
}

func (r *handlers) handleNodeEvent(c *gin.Context) {
	var ev notify.ContainerAlertEvent
	if err := c.ShouldBindJSON(&ev); err != nil {
		respond.Error(c, http.StatusBadRequest, "请求参数错误")
		return
	}
	authNodeID := c.GetString("node_id")
	if authNodeID != "" {
		if ev.NodeID != "" && ev.NodeID != authNodeID {
			respond.Error(c, http.StatusForbidden, "节点认证身份与事件节点 ID 不一致")
			return
		}
		ev.NodeID = authNodeID
	}
	if ev.NodeID == r.app.NodeService.LocalNodeID() || strings.EqualFold(ev.NodeID, "master") {
		respond.Error(c, http.StatusForbidden, "不允许伪造主节点容器事件")
		return
	}
	if r.app.NodeService != nil {
		if node, ok := r.app.NodeService.GetNode(ev.NodeID); ok && node != nil && node.Name != "" {
			ev.NodeName = node.Name
		}
	}
	if r.app.NotifyService != nil {
		if err := r.app.NotifyService.EnqueueEvent(ev); err != nil {
			respond.Error(c, http.StatusServiceUnavailable, err.Error())
			return
		}
	}
	respond.OK(c)
}

func (r *handlers) handleContainerSchedule(c *gin.Context) {
	var reqBody model.ScheduleRequest
	if err := c.ShouldBindJSON(&reqBody); err != nil {
		respond.Error(c, http.StatusBadRequest, "请求参数错误")
		return
	}
	resp, err := r.app.Scheduler.ScheduleContainer(c.Request.Context(), &reqBody)
	if err != nil {
		var validationErr *nodes.ScheduleValidationError
		status := http.StatusInternalServerError
		switch {
		case errors.As(err, &validationErr):
			status = http.StatusBadRequest
		case errors.Is(err, nodes.ErrNodeNotFound):
			status = http.StatusNotFound
		case errors.Is(err, nodes.ErrNodeOffline), errors.Is(err, nodes.ErrDockerUnhealthy):
			status = http.StatusConflict
		case errors.Is(err, nodes.ErrNoAvailableNodes):
			status = http.StatusServiceUnavailable
		}
		respond.Error(c, status, err.Error())
		return
	}
	c.JSON(http.StatusOK, resp)
}

func (r *handlers) handleAllContainers(c *gin.Context) {
	ctx := c.Request.Context()
	withMeta := c.Query("with_meta") == "1"
	localContainers, err := r.app.ContainerService.ListContainersForce(ctx)
	var allNodes []*model.NodeInfo
	if err != nil {
		if ctx.Err() == nil && !errors.Is(err, context.Canceled) {
			r.app.NodeService.RecordLocalDockerFailure(err)
		}
		if !withMeta {
			respond.Error(c, http.StatusInternalServerError, err.Error())
			return
		}
		allNodes = r.app.NodeService.GetRegisteredNodes()
	} else {
		allNodes = r.app.NodeService.GetAllNodesWithLocalContainers(len(localContainers))
	}

	localID := r.app.NodeService.LocalNodeID()
	localNode := &model.NodeInfo{ID: localID, Name: "master", Mode: model.ModeMaster, Status: model.NodeStatusOnline}
	var workers []*model.NodeInfo
	for _, node := range allNodes {
		switch {
		case node.ID == localID:
			localNode = node
		case node.Mode == model.ModeWorker:
			workers = append(workers, node)
		}
	}
	sort.Slice(workers, func(i, j int) bool { return workers[i].ID < workers[j].ID })
	result := appendNodeContainers(make([]containerWithNode, 0, len(localContainers)), localNode, localContainers)
	metadata := make([]containerNodeMetadata, 0, 1+len(workers))
	localMeta := describeContainerNode(localNode)
	localMeta.ContainerCount = len(localContainers)
	if err != nil {
		localMeta.Error = err.Error()
		localMeta.DockerHealthy = false
		localMeta.DockerError = err.Error()
	}
	metadata = append(metadata, localMeta)

	for _, worker := range r.collectWorkerContainers(ctx, workers, withMeta) {
		metadata = append(metadata, worker.metadata)
		result = appendNodeContainers(result, worker.node, worker.containers)
	}
	if withMeta {
		c.JSON(http.StatusOK, gin.H{"containers": result, "nodes": metadata})
		return
	}
	c.JSON(http.StatusOK, result)
}

func describeContainerNode(node *model.NodeInfo) containerNodeMetadata {
	meta := containerNodeMetadata{
		NodeID: node.ID, NodeName: node.Name, Mode: node.Mode, Status: node.Status,
		DockerHealthy: node.IsDockerHealthy(), DockerError: node.DockerError,
	}
	switch {
	case node.Status != model.NodeStatusOnline:
		meta.Error = nodes.ErrNodeOffline.Error()
	case !meta.DockerHealthy:
		if meta.DockerError == "" {
			meta.DockerError = nodes.ErrDockerUnhealthy.Error()
		}
	}
	return meta
}

type workerContainerResult struct {
	node       *model.NodeInfo
	metadata   containerNodeMetadata
	containers []containermodel.ContainerInfo
}

func (r *handlers) collectWorkerContainers(ctx context.Context, workers []*model.NodeInfo, withMeta bool) []workerContainerResult {
	results := make([]workerContainerResult, len(workers))
	var pending sync.WaitGroup
	for i, worker := range workers {
		results[i] = workerContainerResult{node: worker, metadata: describeContainerNode(worker)}
		// Legacy callers still query online Workers regardless of heartbeat health.
		if worker.Status != model.NodeStatusOnline || withMeta && !worker.IsDockerHealthy() {
			continue
		}
		pending.Add(1)
		go func(result *workerContainerResult) {
			defer pending.Done()
			items, err := r.fetchWorkerContainers(ctx, worker)
			if err != nil {
				log.Printf("WARN: failed to fetch containers from worker %s: %v", worker.ID, err)
				result.metadata.Error = err.Error()
			} else {
				result.containers = items
				result.metadata.ContainerCount = len(items)
			}
		}(&results[i])
	}
	pending.Wait()
	return results
}

func appendNodeContainers(result []containerWithNode, node *model.NodeInfo, items []containermodel.ContainerInfo) []containerWithNode {
	sortContainers(items)
	for _, item := range items {
		result = append(result, containerWithNode{ContainerInfo: item, NodeID: node.ID, NodeName: node.Name})
	}
	return result
}

func sortContainers(items []containermodel.ContainerInfo) {
	sort.Slice(items, func(i, j int) bool {
		if items[i].Name != items[j].Name {
			return items[i].Name < items[j].Name
		}
		return items[i].ID < items[j].ID
	})
}

func (r *handlers) fetchWorkerContainers(ctx context.Context, worker *model.NodeInfo) ([]containermodel.ContainerInfo, error) {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	scheme, host := nodes.ParseNodeAddress(worker.Address)
	requestURL := fmt.Sprintf("%s://%s/api/containers", scheme, host)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, requestURL, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("X-Node-ID", "master")
	req.Header.Set("X-Node-Token", middleware.GenerateNodeRequestToken("master", r.app.NodeSecret, http.MethodGet, "/api/containers", ""))
	resp, err := nodes.NewNodeHTTPClient(10 * time.Second).Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("worker returned %s", resp.Status)
	}
	body, err := nodes.ReadWorkerResponse(resp.Body, 16<<20)
	if err != nil {
		return nil, err
	}
	var items []containermodel.ContainerInfo
	if err := json.Unmarshal(body, &items); err != nil {
		return nil, fmt.Errorf("decode worker containers: %w", err)
	}
	return items, nil
}
