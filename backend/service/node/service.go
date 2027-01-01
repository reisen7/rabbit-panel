package node

import (
	"context"
	"fmt"
	"os"
	"sort"
	"strings"
	"sync"
	"time"

	model "rabbit-panel/model/node"
	cacherepo "rabbit-panel/repository/cache"
	dockerrepo "rabbit-panel/repository/docker"
)

// Service 节点服务
type Service struct {
	dockerRepo dockerrepo.Repository
	cacheRepo  cacherepo.Repository
	mode       string
	nodeSecret string
	nodeID     string
	host       string
	port       string

	mu    sync.RWMutex
	nodes map[string]*model.NodeInfo

	localStatsMu   sync.Mutex
	lastLocalStats model.Heartbeat

	workerMu     sync.Mutex
	workerCancel context.CancelFunc
	workerWg     sync.WaitGroup
}

// New 创建节点服务
func New(dr dockerrepo.Repository, cr cacherepo.Repository, mode, nodeSecret, nodeID, host, port string) *Service {
	service := &Service{
		dockerRepo: dr,
		cacheRepo:  cr,
		mode:       mode,
		nodeSecret: nodeSecret,
		nodeID:     nodeID,
		host:       host,
		port:       port,
		nodes:      make(map[string]*model.NodeInfo),
	}
	service.ensureLocalNode()
	return service
}

// LocalNodeID 返回当前进程的节点 ID。
func (s *Service) LocalNodeID() string {
	return s.nodeID
}

func cloneNodeInfo(n *model.NodeInfo) *model.NodeInfo {
	if n == nil {
		return nil
	}
	cp := *n
	if n.DockerHealthy != nil {
		health := *n.DockerHealthy
		cp.DockerHealthy = &health
	}
	if !cp.LastSeen.IsZero() {
		cp.LastSeenStr = cp.LastSeen.Format("2006-01-02 15:04:05")
	}
	if n.Labels != nil {
		cp.Labels = make(map[string]string, len(n.Labels))
		for k, v := range n.Labels {
			cp.Labels[k] = v
		}
	}
	return &cp
}

// RegisterNode 注册节点
func (s *Service) RegisterNode(node *model.NodeInfo) {
	if node == nil {
		return
	}
	stored := cloneNodeInfo(node)
	s.mu.Lock()
	defer s.mu.Unlock()
	// 防护：Master 模式下禁止 Worker 注册覆盖 Master 自身条目，防止劫持调度与代理目标
	if s.mode == model.ModeMaster && stored.Mode == model.ModeWorker &&
		(stored.ID == s.nodeID || strings.EqualFold(stored.ID, "master")) {
		return
	}
	stored.LastSeen = time.Now()
	stored.Status = model.NodeStatusOnline
	// 节点 ID = hostname:port，同一台机器换端口重启会产生新 ID。
	// 注册时把同主机名且已离线的旧 Worker 条目清掉，避免一台机器堆多个节点。
	if stored.Mode == model.ModeWorker {
		host := nodeHostOnly(stored.ID)
		for id, n := range s.nodes {
			if id != stored.ID && id != s.nodeID && n.Mode == model.ModeWorker &&
				n.Status != model.NodeStatusOnline && nodeHostOnly(id) == host {
				delete(s.nodes, id)
			}
		}
	}
	if old, ok := s.nodes[stored.ID]; ok && !stored.IsDockerHealthy() {
		stored.CPU, stored.Memory, stored.Disk, stored.Containers = old.CPU, old.Memory, old.Disk, old.Containers
	}
	if stored.DockerHealthy == nil {
		healthy := true
		stored.DockerHealthy = &healthy
	}
	s.nodes[stored.ID] = stored
}

// nodeHostOnly 取节点 ID 的主机名部分（ID 形如 "hostname:port"）
func nodeHostOnly(id string) string {
	if i := strings.LastIndex(id, ":"); i > 0 {
		return id[:i]
	}
	return id
}

// UpdateHeartbeat 更新节点心跳。节点尚未注册时返回 false，由 Worker 触发重新注册。
func (s *Service) UpdateHeartbeat(nodeID string, resources model.SystemStats, containers int) bool {
	return s.UpdateHeartbeatWithHealth(model.Heartbeat{NodeID: nodeID, CPU: resources.CPU, Memory: resources.Memory, Disk: resources.Disk, Containers: containers})
}

func (s *Service) UpdateHeartbeatWithHealth(heartbeat model.Heartbeat) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	node, ok := s.nodes[heartbeat.NodeID]
	if !ok {
		return false
	}
	applyHeartbeat(node, heartbeat)
	return true
}

func applyHeartbeat(node *model.NodeInfo, hb model.Heartbeat) {
	healthy := hb.DockerHealthy == nil || *hb.DockerHealthy
	node.DockerHealthy = &healthy
	node.DockerError = hb.DockerError
	if healthy {
		node.DockerError = ""
		node.CPU, node.Memory, node.Disk, node.Containers = hb.CPU, hb.Memory, hb.Disk, hb.Containers
	}
	node.LastSeen = time.Now()
	node.Status = model.NodeStatusOnline
}

// GetAllNodes 获取所有节点（返回结构体副本，避免读锁下写入及返回内部指针产生竞态）
func (s *Service) GetAllNodes() []*model.NodeInfo {
	s.ensureLocalNode()
	return s.snapshotNodes()
}

// GetAllNodesWithLocalContainers reuses a successful force-refresh of the local list.
func (s *Service) GetAllNodesWithLocalContainers(count int) []*model.NodeInfo {
	s.collectLocalStats(count, nil)
	return s.snapshotNodes()
}

// GetRegisteredNodes returns the topology without sampling the local Docker.
func (s *Service) GetRegisteredNodes() []*model.NodeInfo {
	return s.snapshotNodes()
}

func (s *Service) snapshotNodes() []*model.NodeInfo {
	s.refreshNodeStatus()
	s.mu.RLock()
	defer s.mu.RUnlock()
	result := make([]*model.NodeInfo, 0, len(s.nodes))
	for _, n := range s.nodes {
		result = append(result, cloneNodeInfo(n))
	}
	// map 遍历顺序随机，排序保证每次刷新列表顺序稳定：主节点在前，其余按名称/ID 排序
	sort.Slice(result, func(i, j int) bool {
		mi, mj := result[i].Mode == model.ModeMaster, result[j].Mode == model.ModeMaster
		if mi != mj {
			return mi
		}
		if result[i].Name != result[j].Name {
			return result[i].Name < result[j].Name
		}
		return result[i].ID < result[j].ID
	})
	return result
}

// ProxyTarget 返回需要转发到的 Worker 地址。本机节点返回空地址。
func (s *Service) ProxyTarget(nodeID string) (string, error) {
	if nodeID == "" || nodeID == s.nodeID {
		return "", nil
	}
	s.refreshNodeStatus()
	s.mu.RLock()
	defer s.mu.RUnlock()
	node, ok := s.nodes[nodeID]
	if !ok {
		return "", fmt.Errorf("节点不存在")
	}
	if node.ID == s.nodeID || node.Mode == model.ModeMaster {
		return "", nil
	}
	if node.Status != model.NodeStatusOnline {
		return "", fmt.Errorf("节点离线")
	}
	if strings.TrimSpace(node.Address) == "" {
		return "", fmt.Errorf("节点地址为空")
	}
	return node.Address, nil
}

// FindNode 按 ID、名称或地址查找节点。
func (s *Service) FindNode(hint string) (*model.NodeInfo, error) {
	hint = strings.TrimSpace(hint)
	if hint == "" {
		return nil, fmt.Errorf("节点名称为空")
	}
	s.ensureLocalNode()
	s.refreshNodeStatus()
	s.mu.RLock()
	defer s.mu.RUnlock()

	if n, ok := s.nodes[hint]; ok {
		return cloneNodeInfo(n), nil
	}
	var matches []*model.NodeInfo
	for _, n := range s.nodes {
		if strings.EqualFold(n.Name, hint) || strings.EqualFold(n.ID, hint) ||
			strings.EqualFold(n.Address, hint) || strings.EqualFold(stripNodeScheme(n.Address), hint) {
			matches = append(matches, cloneNodeInfo(n))
		}
	}
	if len(matches) == 1 {
		return matches[0], nil
	}
	if len(matches) > 1 {
		return nil, fmt.Errorf("节点名称不唯一: %s", hint)
	}
	names := make([]string, 0, len(s.nodes))
	for _, n := range s.nodes {
		if strings.TrimSpace(n.Name) != "" {
			names = append(names, n.Name)
			continue
		}
		names = append(names, n.ID)
	}
	sort.Strings(names)
	if len(names) == 0 {
		return nil, fmt.Errorf("节点不存在: %s", hint)
	}
	return nil, fmt.Errorf("节点不存在: %s。可用节点: %s", hint, strings.Join(names, "、"))
}

// GetNode 获取单个节点（返回副本，避免读锁下写入与指针逃逸）
func (s *Service) GetNode(nodeID string) (*model.NodeInfo, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	node, ok := s.nodes[nodeID]
	if !ok {
		return nil, false
	}
	return cloneNodeInfo(node), true
}

// ObserveWorker serializes a short, non-blocking observation with heartbeat
// updates and deletion. A topology snapshot may already be stale by the time
// the watcher reaches this Worker. The callback must not re-enter the service.
func (s *Service) ObserveWorker(id string, observe func(model.NodeInfo)) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if worker := s.nodes[id]; worker != nil && worker.Mode == model.ModeWorker && id != s.nodeID {
		observe(*cloneNodeInfo(worker))
	}
}

// RemoveNode 移除节点
func (s *Service) RemoveNode(nodeID string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.nodes, nodeID)
}

// SelectBestNode 选择最佳节点（CPU 和内存负载最低，返回副本）
func (s *Service) SelectBestNode() (*model.NodeInfo, error) {
	return s.SelectBestNodeWithConstraints(nil)
}

// SelectBestNodeWithConstraints selects the least-loaded online node matching all labels.
func (s *Service) SelectBestNodeWithConstraints(constraints map[string]string) (*model.NodeInfo, error) {
	s.ensureLocalNode()
	s.refreshNodeStatus()
	s.mu.RLock()
	defer s.mu.RUnlock()
	var best *model.NodeInfo
	for _, n := range s.nodes {
		if n.Status != model.NodeStatusOnline || !n.IsDockerHealthy() {
			continue
		}
		matched := true
		for key, value := range constraints {
			if n.Labels == nil || n.Labels[key] != value {
				matched = false
				break
			}
		}
		if !matched {
			continue
		}
		load := (n.CPU + n.Memory) / 2
		if best == nil || load < (best.CPU+best.Memory)/2 ||
			(load == (best.CPU+best.Memory)/2 && (n.ID < best.ID || n.ID == best.ID && n.Name < best.Name)) {
			best = n
		}
	}
	if best == nil {
		return nil, ErrNoAvailableNodes
	}
	return cloneNodeInfo(best), nil
}

// GetMode 获取运行模式
func (s *Service) GetMode() string {
	return s.mode
}

// localMasterName 是主节点在界面上的名称。容器里主机名通常是容器 ID，不适合展示。
func LocalMasterName() string {
	name := strings.TrimSpace(os.Getenv("NODE_NAME"))
	if name == "" {
		return "master"
	}
	return name
}

func (s *Service) ensureLocalNode() {
	if s.mode != "master" {
		return
	}

	s.localStats(context.Background())
}

// RecordLocalDockerFailure updates health when the aggregate endpoint cannot list Docker.
func (s *Service) RecordLocalDockerFailure(err error) {
	s.collectLocalStats(0, err)
}

func (s *Service) updateLocalNode(hb model.Heartbeat) {
	if s.mode != model.ModeMaster {
		return
	}

	address := s.host
	if address == "" || address == "0.0.0.0" {
		address = "127.0.0.1"
	}
	if s.port != "" {
		address = address + ":" + s.port
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	node, ok := s.nodes[s.nodeID]
	if !ok {
		node = &model.NodeInfo{
			ID:      s.nodeID,
			Address: address,
			Mode:    model.ModeMaster,
			Labels:  map[string]string{},
		}
		s.nodes[s.nodeID] = node
	}
	node.Name = LocalMasterName()
	node.Mode = model.ModeMaster
	node.Address = address

	// Local sampling already preserved its last successful metrics, including
	// when the latest Docker call failed. Apply that snapshot as one update.
	node.CPU, node.Memory, node.Disk, node.Containers = hb.CPU, hb.Memory, hb.Disk, hb.Containers
	applyHeartbeat(node, hb)
}

const nodeOfflineAfter = 30 * time.Second

// refreshNodeStatus 将长时间没有心跳的远程节点标为离线。
func (s *Service) refreshNodeStatus() {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := time.Now()
	for _, n := range s.nodes {
		if n.ID == s.nodeID {
			continue
		}
		if now.Sub(n.LastSeen) > nodeOfflineAfter {
			n.Status = model.NodeStatusOffline
		}
	}
}

var (
	ErrNodeNotFound     = &NodeError{"node not found"}
	ErrNodeOffline      = &NodeError{"node is offline"}
	ErrNoAvailableNodes = &NodeError{"no available nodes with healthy Docker"}
	ErrDockerUnhealthy  = &NodeError{"node Docker is unhealthy"}
)

type NodeError struct {
	msg string
}

func (e *NodeError) Error() string {
	return e.msg
}
