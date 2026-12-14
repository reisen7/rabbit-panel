package service

import (
	"context"
	"fmt"
	"net"
	"os"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/docker/docker/api/types"

	"rabbit-panel/model"
	"rabbit-panel/repository"
	"rabbit-panel/tool"
)

// NodeService 节点服务
type NodeService struct {
	dockerRepo repository.IDockerRepository
	cacheRepo  repository.ICacheRepository
	mode       string
	nodeSecret string
	nodeID     string
	host       string
	port       string

	mu    sync.RWMutex
	nodes map[string]*model.NodeInfo

	workerMu     sync.Mutex
	workerCancel context.CancelFunc
	workerWg     sync.WaitGroup
}

// NewNodeService 创建节点服务
func NewNodeService(dr repository.IDockerRepository, cr repository.ICacheRepository, mode, nodeSecret, nodeID, host, port string) *NodeService {
	service := &NodeService{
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

// ValidateNodeAddress 校验节点自报地址的格式。
// 注册端点只凭 NODE_SECRET 认证，地址若不校验，攻击者可借 userinfo/路径变形
// 伪装或混淆代理目标。合法形式为 [http(s)://]host:port，不允许用户信息、路径、查询串。
func ValidateNodeAddress(address string) error {
	raw := strings.TrimSpace(address)
	if raw == "" {
		return fmt.Errorf("节点地址为空")
	}
	rest := raw
	if idx := strings.Index(rest, "://"); idx >= 0 {
		scheme := strings.ToLower(rest[:idx])
		if scheme != "http" && scheme != "https" {
			return fmt.Errorf("节点地址协议仅支持 http/https")
		}
		rest = rest[idx+3:]
	}
	if rest == "" {
		return fmt.Errorf("节点地址缺少主机")
	}
	if strings.ContainsAny(rest, "/?#@") {
		return fmt.Errorf("节点地址只能包含主机与端口")
	}
	host, port, err := net.SplitHostPort(rest)
	if err != nil {
		return fmt.Errorf("节点地址必须是 host:port 形式")
	}
	if strings.TrimSpace(host) == "" {
		return fmt.Errorf("节点地址缺少主机")
	}
	p, err := strconv.Atoi(port)
	if err != nil || p < 1 || p > 65535 {
		return fmt.Errorf("节点端口无效")
	}
	if ip := net.ParseIP(host); ip != nil {
		if isBlockedNodeIP(ip, allowLoopbackNodeAddr()) {
			return fmt.Errorf("节点地址指向受限或元数据网段，已拒绝")
		}
	} else {
		if !validNodeHostname(host) {
			return fmt.Errorf("节点主机名无效")
		}
		if !allowLoopbackNodeAddr() && isLoopbackHostname(host) {
			return fmt.Errorf("节点地址不允许使用本地环回主机名")
		}
	}
	return nil
}

var awsIPv6MetadataIP = net.ParseIP("fd00:ec2::254")

// allowLoopbackNodeAddr 仅在显式配置 NODE_ALLOW_LOOPBACK=true（本机联调/单测）时允许环回节点地址。
// 链路本地与云元数据地址（169.254.0.0/16、fe80::/10、fd00:ec2::254 等）始终禁止。
func allowLoopbackNodeAddr() bool {
	switch strings.ToLower(strings.TrimSpace(os.Getenv("NODE_ALLOW_LOOPBACK"))) {
	case "1", "true", "yes", "on":
		return true
	default:
		return false
	}
}

func isLoopbackHostname(host string) bool {
	lower := strings.ToLower(strings.TrimSuffix(strings.TrimSpace(host), "."))
	return lower == "localhost" || strings.HasSuffix(lower, ".localhost")
}

// isBlockedNodeIP 拦截 SSRF 高危目标：未指定地址、链路本地/云元数据、组播；
// 默认同时拦截环回地址（127.0.0.0/8、::1），局域网私网（10/172.16/192.168）保持放行。
func isBlockedNodeIP(ip net.IP, allowLoopback bool) bool {
	if ip == nil {
		return true
	}
	if ip.IsUnspecified() || ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() || ip.IsMulticast() {
		return true
	}
	if awsIPv6MetadataIP != nil && ip.Equal(awsIPv6MetadataIP) {
		return true
	}
	if !allowLoopback && ip.IsLoopback() {
		return true
	}
	return false
}

// validNodeHostname 放宽版主机名校验：字母/数字/点/连字符/下划线（兼容 docker 服务名），
// 不允许空白与控制字符。
func validNodeHostname(host string) bool {
	if len(host) == 0 || len(host) > 253 {
		return false
	}
	for _, r := range host {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9':
		case r == '.', r == '-', r == '_':
		default:
			return false
		}
	}
	return true
}

// ValidateNodeID 校验节点自报 ID：非空、限长、无空白与控制字符。
// 节点 ID 是节点 map 的键，出现在 HMAC 令牌消息与 HTTP 头中，
// 不能携带路径/URL 语义字符（/ \ @ ? # & = %），
// 避免被用于路径穿越、URL 解析混淆或头/查询串拼接攻击。
// 冒号、点、横线、下划线与 Unicode 字母仍然合法（如 worker-1、hostname:10001）。
func ValidateNodeID(id string) error {
	if strings.TrimSpace(id) == "" {
		return fmt.Errorf("节点 ID 为空")
	}
	if len(id) > 255 {
		return fmt.Errorf("节点 ID 过长")
	}
	if strings.ContainsAny(id, `/\@?#&=%`) {
		return fmt.Errorf("节点 ID 含非法字符")
	}
	for _, r := range id {
		if r < 0x20 || r == 0x7f || r == ' ' {
			return fmt.Errorf("节点 ID 含非法字符")
		}
	}
	return nil
}

// LocalNodeID 返回当前进程的节点 ID。
func (s *NodeService) LocalNodeID() string {
	return s.nodeID
}

func cloneNodeInfo(n *model.NodeInfo) *model.NodeInfo {
	if n == nil {
		return nil
	}
	cp := *n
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
func (s *NodeService) RegisterNode(node *model.NodeInfo) {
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
func (s *NodeService) UpdateHeartbeat(nodeID string, resources model.SystemStats, containers int) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	node, ok := s.nodes[nodeID]
	if !ok {
		return false
	}
	node.CPU = resources.CPU
	node.Memory = resources.Memory
	node.Disk = resources.Disk
	node.Containers = containers
	node.LastSeen = time.Now()
	node.Status = model.NodeStatusOnline
	return true
}

// GetAllNodes 获取所有节点（返回结构体副本，避免读锁下写入及返回内部指针产生竞态）
func (s *NodeService) GetAllNodes() []*model.NodeInfo {
	s.ensureLocalNode()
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
func (s *NodeService) ProxyTarget(nodeID string) (string, error) {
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
func (s *NodeService) FindNode(hint string) (*model.NodeInfo, error) {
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
func (s *NodeService) GetNode(nodeID string) (*model.NodeInfo, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	node, ok := s.nodes[nodeID]
	if !ok {
		return nil, false
	}
	return cloneNodeInfo(node), true
}

// RemoveNode 移除节点
func (s *NodeService) RemoveNode(nodeID string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.nodes, nodeID)
}

// SelectBestNode 选择最佳节点（CPU 和内存负载最低，返回副本）
func (s *NodeService) SelectBestNode() (*model.NodeInfo, error) {
	s.ensureLocalNode()
	s.refreshNodeStatus()
	s.mu.RLock()
	defer s.mu.RUnlock()
	var best *model.NodeInfo
	minLoad := 100.0
	for _, n := range s.nodes {
		if n.Status != model.NodeStatusOnline {
			continue
		}
		load := (n.CPU + n.Memory) / 2
		if load < minLoad {
			minLoad = load
			best = n
		}
	}
	if best == nil {
		return nil, ErrNoAvailableNodes
	}
	return cloneNodeInfo(best), nil
}

// GetMode 获取运行模式
func (s *NodeService) GetMode() string {
	return s.mode
}

// localMasterName 是主节点在界面上的名称。容器里主机名通常是容器 ID，不适合展示。
func localMasterName() string {
	name := strings.TrimSpace(os.Getenv("NODE_NAME"))
	if name == "" {
		return "master"
	}
	return name
}

func (s *NodeService) ensureLocalNode() {
	if s.mode != "master" {
		return
	}

	address := s.host
	if address == "" || address == "0.0.0.0" {
		address = "127.0.0.1"
	}
	if s.port != "" {
		address = address + ":" + s.port
	}

	cpu, _ := tool.GetCPUUsage()
	mem, _ := tool.GetMemoryUsage()
	disk, _ := tool.GetDiskUsage()
	listCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	containers, _ := s.dockerRepo.ContainerList(listCtx, types.ContainerListOptions{All: true})
	cancel()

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
	node.Name = localMasterName()
	node.Mode = model.ModeMaster
	node.Address = address

	node.CPU = cpu
	node.Memory = mem.Usage
	node.Disk = disk.Usage
	node.Containers = len(containers)
	node.LastSeen = time.Now()
	node.Status = model.NodeStatusOnline
}

const nodeOfflineAfter = 30 * time.Second

// refreshNodeStatus 将长时间没有心跳的远程节点标为离线。
func (s *NodeService) refreshNodeStatus() {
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

var ErrNoAvailableNodes = &NodeError{"no available nodes"}

type NodeError struct {
	msg string
}

func (e *NodeError) Error() string {
	return e.msg
}
