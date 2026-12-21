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
	localContainers, err := r.app.ContainerService.ListContainersForce(c.Request.Context())
	if err != nil {
		if c.Request.Context().Err() == nil && !errors.Is(err, context.Canceled) {
			r.app.NodeService.RecordLocalDockerFailure(err)
		}
		respond.Error(c, http.StatusInternalServerError, err.Error())
		return
	}
	allNodes := r.app.NodeService.GetAllNodesWithLocalContainers(len(localContainers))
	localNode, ok := r.app.NodeService.GetNode(r.app.NodeService.LocalNodeID())
	if !ok || localNode == nil {
		localNode = &model.NodeInfo{ID: r.app.NodeService.LocalNodeID(), Name: "master"}
	}
	sortContainers(localContainers)
	result := make([]containerWithNode, 0, len(localContainers))
	for _, item := range localContainers {
		result = append(result, containerWithNode{ContainerInfo: item, NodeID: localNode.ID, NodeName: localNode.Name})
	}

	workers := make([]*model.NodeInfo, 0)
	for _, node := range allNodes {
		if node.Mode == model.ModeWorker && node.Status == model.NodeStatusOnline {
			workers = append(workers, node)
		}
	}
	sort.Slice(workers, func(i, j int) bool {
		if workers[i].ID != workers[j].ID {
			return workers[i].ID < workers[j].ID
		}
		return workers[i].Name < workers[j].Name
	})

	type workerResult struct {
		index      int
		containers []containermodel.ContainerInfo
	}
	results := make(chan workerResult, len(workers))
	var wg sync.WaitGroup
	for index, worker := range workers {
		index, worker := index, worker
		wg.Add(1)
		go func() {
			defer wg.Done()
			items, err := r.fetchWorkerContainers(c.Request.Context(), worker)
			if err != nil {
				log.Printf("WARN: failed to fetch containers from worker %s: %v", worker.ID, err)
				return
			}
			sortContainers(items)
			results <- workerResult{index: index, containers: items}
		}()
	}
	wg.Wait()
	close(results)
	workerContainers := make([][]containermodel.ContainerInfo, len(workers))
	for item := range results {
		workerContainers[item.index] = item.containers
	}
	for index, items := range workerContainers {
		worker := workers[index]
		for _, item := range items {
			result = append(result, containerWithNode{ContainerInfo: item, NodeID: worker.ID, NodeName: worker.Name})
		}
	}
	c.JSON(http.StatusOK, result)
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
