package node

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"sort"
	"sync"
	"time"

	"github.com/gin-gonic/gin"

	"rabbit-panel/middleware"
	containermodel "rabbit-panel/model/container"
	model "rabbit-panel/model/node"
	nodes "rabbit-panel/service/node"
)

func (r *handlers) handleAllPorts(c *gin.Context) {
	ctx, cancel := context.WithTimeout(c.Request.Context(), 10*time.Second)
	defer cancel()

	localPorts, localErr := r.app.ContainerService.ListPortMappings(ctx)
	var allNodes []*model.NodeInfo
	if localErr != nil {
		if ctx.Err() == nil && !errors.Is(localErr, context.Canceled) {
			r.app.NodeService.RecordLocalDockerFailure(localErr)
		}
		allNodes = r.app.NodeService.GetRegisteredNodes()
	} else {
		localID := r.app.NodeService.LocalNodeID()
		localContainerCount := 0
		if localNode, ok := r.app.NodeService.GetNode(localID); ok && localNode != nil {
			localContainerCount = localNode.Containers
		}
		allNodes = r.app.NodeService.GetAllNodesWithLocalContainers(localContainerCount)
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

	result := make([]containermodel.NodePortMapping, 0, len(localPorts))
	localMeta := describeContainerNode(localNode)
	localMeta.ContainerCount = countDistinctContainers(localPorts)
	if localErr != nil {
		localMeta.Error = localErr.Error()
		localMeta.DockerHealthy = false
		localMeta.DockerError = localErr.Error()
	}
	metadata := make([]containerNodeMetadata, 0, 1+len(workers))
	metadata = append(metadata, localMeta)
	result = appendNodePorts(result, localNode, localPorts)

	for _, worker := range r.collectWorkerPorts(ctx, workers) {
		metadata = append(metadata, worker.metadata)
		result = appendNodePorts(result, worker.node, worker.ports)
	}

	sort.Slice(result, func(i, j int) bool {
		a, b := result[i], result[j]
		if a.HostPort != b.HostPort {
			return a.HostPort < b.HostPort
		}
		if a.Protocol != b.Protocol {
			return a.Protocol < b.Protocol
		}
		if a.NodeName != b.NodeName {
			return a.NodeName < b.NodeName
		}
		if a.ContainerName != b.ContainerName {
			return a.ContainerName < b.ContainerName
		}
		if a.HostIP != b.HostIP {
			return a.HostIP < b.HostIP
		}
		if a.ContainerPort != b.ContainerPort {
			return a.ContainerPort < b.ContainerPort
		}
		if a.ContainerID != b.ContainerID {
			return a.ContainerID < b.ContainerID
		}
		return a.NodeID < b.NodeID
	})
	c.JSON(http.StatusOK, gin.H{"ports": result, "nodes": metadata})
}

func appendNodePorts(result []containermodel.NodePortMapping, node *model.NodeInfo, items []containermodel.NodePortMapping) []containermodel.NodePortMapping {
	for _, item := range items {
		item.NodeID = node.ID
		item.NodeName = node.Name
		result = append(result, item)
	}
	return result
}

func countDistinctContainers(items []containermodel.NodePortMapping) int {
	seen := make(map[string]struct{}, len(items))
	for _, item := range items {
		if item.ContainerID == "" {
			continue
		}
		seen[item.ContainerID] = struct{}{}
	}
	return len(seen)
}

type workerPortResult struct {
	node     *model.NodeInfo
	metadata containerNodeMetadata
	ports    []containermodel.NodePortMapping
}

func (r *handlers) collectWorkerPorts(ctx context.Context, workers []*model.NodeInfo) []workerPortResult {
	results := make([]workerPortResult, len(workers))
	var pending sync.WaitGroup
	for i, worker := range workers {
		results[i] = workerPortResult{node: worker, metadata: describeContainerNode(worker)}
		if worker.Status != model.NodeStatusOnline || !worker.IsDockerHealthy() {
			continue
		}
		pending.Add(1)
		go func(result *workerPortResult) {
			defer pending.Done()
			items, err := r.fetchWorkerPorts(ctx, worker)
			if err != nil {
				log.Printf("WARN: failed to fetch ports from worker %s: %v", worker.ID, err)
				result.metadata.Error = err.Error()
				return
			}
			result.ports = items
			result.metadata.ContainerCount = countDistinctContainers(items)
		}(&results[i])
	}
	pending.Wait()
	return results
}

func (r *handlers) fetchWorkerPorts(ctx context.Context, worker *model.NodeInfo) ([]containermodel.NodePortMapping, error) {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	scheme, host := nodes.ParseNodeAddress(worker.Address)
	requestURL := fmt.Sprintf("%s://%s/api/containers/ports", scheme, host)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, requestURL, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("X-Node-ID", "master")
	req.Header.Set("X-Node-Token", middleware.GenerateNodeRequestToken("master", r.app.NodeSecret, http.MethodGet, "/api/containers/ports", ""))
	resp, err := nodes.NewNodeHTTPClient(10 * time.Second).Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("worker returned %s", resp.Status)
	}
	body, err := nodes.ReadWorkerResponse(resp.Body, 8<<20)
	if err != nil {
		return nil, err
	}
	var payload struct {
		Ports []containermodel.NodePortMapping `json:"ports"`
	}
	if err := json.Unmarshal(body, &payload); err != nil {
		return nil, fmt.Errorf("decode worker ports: %w", err)
	}
	if payload.Ports == nil {
		return make([]containermodel.NodePortMapping, 0), nil
	}
	return payload.Ports, nil
}
