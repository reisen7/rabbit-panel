package node

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/docker/docker/api/types"
	"github.com/docker/docker/api/types/container"

	"rabbit-panel/middleware"
	containermodel "rabbit-panel/model/container"
	model "rabbit-panel/model/node"
	dockerrepo "rabbit-panel/repository/docker"
	containers "rabbit-panel/service/container"
	"rabbit-panel/service/docker"
)

// Scheduler 容器调度器
type Scheduler struct {
	nodeService *Service
	dockerRepo  dockerrepo.Repository
	registry    *docker.RegistryService
	nodeSecret  string
}

// ScheduleValidationError identifies malformed scheduling input so routers can
// return a client error while preserving 500s for runtime failures.
type ScheduleValidationError struct{ message string }

func (e *ScheduleValidationError) Error() string { return e.message }

// NewScheduler 创建调度器
func NewScheduler(ns *Service, dr dockerrepo.Repository, nodeSecret string, registry *docker.RegistryService) *Scheduler {
	return &Scheduler{
		nodeService: ns,
		dockerRepo:  dr,
		registry:    registry,
		nodeSecret:  nodeSecret,
	}
}

// ScheduleContainer 调度容器到最佳节点
func (s *Scheduler) ScheduleContainer(ctx context.Context, req *model.ScheduleRequest) (*model.ScheduleResponse, error) {
	normalized, err := normalizeScheduleRequest(req)
	if err != nil {
		return nil, err
	}

	var targetNode *model.NodeInfo

	if normalized.NodeID != "" {
		if normalized.NodeID == s.nodeService.LocalNodeID() {
			s.nodeService.ensureLocalNode()
		}
		s.nodeService.refreshNodeStatus()
		var ok bool
		targetNode, ok = s.nodeService.GetNode(normalized.NodeID)
		if !ok {
			return nil, fmt.Errorf("%w: %s", ErrNodeNotFound, normalized.NodeID)
		}
		if targetNode.Status != model.NodeStatusOnline {
			return nil, fmt.Errorf("%w: %s", ErrNodeOffline, normalized.NodeID)
		}
		if !targetNode.IsDockerHealthy() {
			return nil, fmt.Errorf("%w: %s: %s", ErrDockerUnhealthy, targetNode.ID, targetNode.DockerError)
		}
	} else {
		targetNode, err = s.nodeService.SelectBestNodeWithConstraints(normalized.Constraints)
		if err != nil {
			return nil, err
		}
	}

	// Create locally when the selected node is the Master.
	if targetNode.Mode == model.ModeMaster {
		return s.createLocalContainer(ctx, normalized, targetNode)
	}

	// Forward to worker node
	return s.forwardToWorker(ctx, targetNode, normalized)
}

type normalizedScheduleRequest struct {
	Image       string
	Name        string
	NodeID      string
	Constraints map[string]string
	Labels      map[string]string
	Ports       []containers.PublishedPort
	Env         []containermodel.EnvVar
}

func normalizeScheduleRequest(req *model.ScheduleRequest) (*normalizedScheduleRequest, error) {
	if req == nil || strings.TrimSpace(req.Image) == "" {
		return nil, &ScheduleValidationError{message: "镜像名称不能为空"}
	}
	normalized := &normalizedScheduleRequest{
		Image: strings.TrimSpace(req.Image), Name: strings.TrimSpace(req.Name),
		NodeID: strings.TrimSpace(req.NodeID), Constraints: req.Constraints, Labels: req.Labels,
		Ports: make([]containers.PublishedPort, 0, len(req.Ports)),
		Env:   make([]containermodel.EnvVar, 0, len(req.Env)),
	}
	for _, key := range slices.Sorted(maps.Keys(req.Ports)) {
		host, target := key, req.Ports[key]
		switch {
		case strings.Contains(target, ":"):
			if strings.Contains(key, ":") {
				return nil, &ScheduleValidationError{message: fmt.Sprintf("无效端口映射 %q:%q", key, target)}
			}
			host, target, _ = strings.Cut(target, ":")
		case strings.TrimSpace(target) == "":
			host, target, _ = strings.Cut(key, ":")
		}
		port, err := containers.ParsePublishedPort(host, target)
		if err != nil {
			return nil, &ScheduleValidationError{message: err.Error()}
		}
		normalized.Ports = append(normalized.Ports, port)
	}
	env := make(map[string]string, len(req.Env))
	for _, key := range slices.Sorted(maps.Keys(req.Env)) {
		if trimmed := strings.TrimSpace(key); trimmed != "" {
			env[trimmed] = req.Env[key]
		}
	}
	for _, key := range slices.Sorted(maps.Keys(env)) {
		normalized.Env = append(normalized.Env, containermodel.EnvVar{Key: key, Value: env[key]})
	}
	return normalized, nil
}

// createLocalContainer 在本地创建容器
func (s *Scheduler) createLocalContainer(ctx context.Context, req *normalizedScheduleRequest, node *model.NodeInfo) (*model.ScheduleResponse, error) {
	_, _, err := s.dockerRepo.ImageInspectWithRaw(ctx, req.Image)
	if err != nil {
		opts := types.ImagePullOptions{}
		if s.registry != nil {
			opts = s.registry.PullOptions(req.Image)
		}
		if err := dockerrepo.PullImage(ctx, s.dockerRepo, dockerrepo.PullRequest{Name: req.Image, Options: opts}); err != nil {
			return nil, fmt.Errorf("拉取镜像失败: %w", err)
		}
	}

	containerConfig := &container.Config{
		Image: req.Image,
	}
	if len(req.Labels) > 0 {
		containerConfig.Labels = make(map[string]string, len(req.Labels))
		for key, value := range req.Labels {
			containerConfig.Labels[key] = value
		}
	}

	for _, env := range req.Env {
		containerConfig.Env = append(containerConfig.Env, env.Key+"="+env.Value)
	}

	hostConfig := &container.HostConfig{}
	containers.ApplyPublishedPorts(containerConfig, hostConfig, req.Ports)

	resp, err := s.dockerRepo.ContainerCreate(ctx, containerConfig, hostConfig, nil, nil, req.Name)
	if err != nil {
		return nil, err
	}

	if err := s.dockerRepo.ContainerStart(ctx, resp.ID, container.StartOptions{}); err != nil {
		_ = s.dockerRepo.ContainerRemove(ctx, resp.ID, container.RemoveOptions{Force: true})
		return nil, err
	}

	return &model.ScheduleResponse{
		Status:   "success",
		NodeID:   node.ID,
		NodeName: node.Name,
		Container: map[string]interface{}{
			"status": "running",
			"id":     shortID(resp.ID),
			"name":   req.Name,
		},
	}, nil
}

// forwardToWorker 转发请求到 Worker 节点
func (s *Scheduler) forwardToWorker(ctx context.Context, targetNode *model.NodeInfo, req *normalizedScheduleRequest) (*model.ScheduleResponse, error) {
	containerConfig := map[string]interface{}{"image": req.Image, "name": req.Name, "ports": req.Ports, "env": req.Env, "labels": req.Labels}
	jsonData, err := json.Marshal(containerConfig)
	if err != nil {
		return nil, err
	}
	scheme, host := ParseNodeAddress(targetNode.Address)
	workerURL := fmt.Sprintf("%s://%s/api/containers/run", scheme, host)

	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, workerURL, bytes.NewBuffer(jsonData))
	if err != nil {
		return nil, err
	}
	httpReq.Header.Set("Content-Type", "application/json")
	httpReq.Header.Set("X-Node-ID", "master")
	httpReq.Header.Set("X-Node-Token", middleware.GenerateNodeRequestToken("master", s.nodeSecret, http.MethodPost, "/api/containers/run", ""))

	client := NewNodeHTTPClient(30 * time.Second)
	resp, err := client.Do(httpReq)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	body, err := ReadWorkerResponse(resp.Body, 1<<20)
	if err != nil {
		return nil, err
	}
	var result struct {
		Status      string `json:"status"`
		ID          string `json:"id"`
		ContainerID string `json:"container_id"`
		Error       string `json:"error"`
	}
	decodeErr := json.Unmarshal(body, &result)
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		if decodeErr == nil && result.Error != "" {
			return nil, fmt.Errorf("worker request failed: %s", result.Error)
		}
		return nil, fmt.Errorf("worker request failed with status %s", resp.Status)
	}
	if decodeErr != nil {
		return nil, fmt.Errorf("decode worker response: %w", decodeErr)
	}
	containerID := strings.TrimSpace(result.ID)
	if containerID == "" {
		containerID = strings.TrimSpace(result.ContainerID)
	}
	if result.Status != "success" || containerID == "" {
		return nil, fmt.Errorf("invalid worker response: status=%q, container_id=%q, error=%q", result.Status, containerID, result.Error)
	}

	return &model.ScheduleResponse{
		Status:    "success",
		NodeID:    targetNode.ID,
		NodeName:  targetNode.Name,
		Container: map[string]interface{}{"status": "running", "id": shortID(containerID), "name": req.Name},
	}, nil
}

func shortID(id string) string {
	if len(id) > 12 {
		return id[:12]
	}
	return id
}
