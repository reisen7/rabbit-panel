package node

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"

	"github.com/docker/docker/api/types"

	"rabbit-panel/middleware"
	model "rabbit-panel/model/node"
	"rabbit-panel/tool"
)

var workerReportInterval = 10 * time.Second

// StartWorker 在 Worker 模式下向 Master 注册并持续发送心跳。
// MASTER_URL 为空时无法加入集群。NODE_ADDRESS 是 Master 能访问到的地址（宿主机 IP:端口）。
// scheme 为本节点协议（https 时注册地址会带上协议前缀，便于 Master 转发）。
func (s *Service) StartWorker(masterURL, nodeName, advertiseAddr, scheme string) {
	s.StartWorkerWithContext(context.Background(), masterURL, nodeName, advertiseAddr, scheme)
}

// StartWorkerWithContext 以可取消的父上下文启动 Worker 注册与心跳循环。
func (s *Service) StartWorkerWithContext(parentCtx context.Context, masterURL, nodeName, advertiseAddr, scheme string) {
	if s.mode != model.ModeWorker {
		return
	}
	masterURL = strings.TrimRight(strings.TrimSpace(masterURL), "/")
	if masterURL == "" {
		log.Println("Worker 模式未设置 MASTER_URL，不会向 Master 注册")
		return
	}
	if !strings.Contains(masterURL, "://") {
		// 未写协议时按本节点协议推断（本节点启用 HTTPS 才用 https）
		if scheme == "https" {
			masterURL = "https://" + masterURL
		} else {
			masterURL = "http://" + masterURL
		}
	}
	if parentCtx == nil {
		parentCtx = context.Background()
	}

	s.workerMu.Lock()
	if s.workerCancel != nil {
		s.workerCancel()
	}
	ctx, cancel := context.WithCancel(parentCtx)
	s.workerCancel = cancel
	s.workerWg.Add(1)
	s.workerMu.Unlock()

	go func() {
		defer s.workerWg.Done()
		s.workerLoop(ctx, masterURL, strings.TrimSpace(nodeName), strings.TrimSpace(advertiseAddr), scheme)
	}()
}

// StopWorker 停止 Worker 心跳循环，并等待协程在 ctx 截止前退出。
func (s *Service) StopWorker(ctx context.Context) {
	s.workerMu.Lock()
	cancel := s.workerCancel
	s.workerCancel = nil
	s.workerMu.Unlock()
	if cancel != nil {
		cancel()
	}
	done := make(chan struct{})
	go func() {
		s.workerWg.Wait()
		close(done)
	}()
	select {
	case <-done:
	case <-ctx.Done():
	}
}

func (s *Service) workerLoop(ctx context.Context, masterURL, nodeName, advertiseAddr, scheme string) {
	log.Printf("Worker 开始连接 Master: %s", masterURL)
	if strings.HasPrefix(masterURL, "https://") {
		log.Printf("Worker 使用 HTTPS 连接 Master（如为自签证书，请设置 NODE_TLS_INSECURE=true 或 NODE_CA_FILE）")
	}
	client := NewNodeHTTPClient(8 * time.Second)
	registered := false

	report := func() {
		if ctx.Err() != nil {
			return
		}
		addr, err := s.resolveAdvertiseAddr(masterURL, advertiseAddr)
		if err != nil {
			log.Printf("Worker 无法确定对外地址: %v", err)
			registered = false
			return
		}
		addr = WithNodeScheme(addr, scheme)

		// 每周期仅采集一次本地指标，避免 register + heartbeat 双重采集与双倍 HTTP 请求。
		stats := s.localStats(ctx)
		if ctx.Err() != nil {
			return
		}

		if registered {
			if err := s.heartbeatToMaster(ctx, client, masterURL, stats); err == nil {
				return
			} else if ctx.Err() != nil {
				return
			} else {
				// Master 重启或节点被清理时，心跳会失败，立即回退到重新注册。
				log.Printf("Worker 心跳失败，尝试重新注册: %v", err)
				registered = false
			}
		}

		if err := s.registerWithMaster(ctx, client, masterURL, nodeName, addr, stats); err != nil {
			if ctx.Err() == nil {
				log.Printf("Worker 注册失败: %v", err)
			}
			registered = false
			return
		}
		log.Printf("Worker 已注册到 Master，节点 %s，地址 %s", s.displayName(nodeName), addr)
		registered = true
	}

	report()
	ticker := time.NewTicker(workerReportInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			report()
		}
	}
}

func (s *Service) displayName(nodeName string) string {
	if nodeName != "" {
		return nodeName
	}
	hostname, err := os.Hostname()
	if err != nil || hostname == "" {
		return s.nodeID
	}
	return hostname
}

func (s *Service) resolveAdvertiseAddr(masterURL, advertiseAddr string) (string, error) {
	// 允许 NODE_ADDRESS 直接带协议前缀（如 https://192.168.1.20:10001）
	advertiseAddr = hostPortOnly(advertiseAddr, s.port)
	if advertiseAddr != "" {
		if !strings.Contains(advertiseAddr, ":") && s.port != "" {
			return advertiseAddr + ":" + s.port, nil
		}
		return advertiseAddr, nil
	}

	ip := detectOutboundIP(masterURL)
	if ip == "" {
		return "", fmt.Errorf("未设置 NODE_ADDRESS，且无法探测本机 IP。Docker 部署请设置为宿主机 IP:%s", s.port)
	}
	if s.port == "" {
		return ip, nil
	}
	return net.JoinHostPort(ip, s.port), nil
}

func detectOutboundIP(masterURL string) string {
	target, err := masterDialAddr(masterURL)
	if err != nil {
		return ""
	}
	conn, err := net.DialTimeout("udp", target, 2*time.Second)
	if err != nil {
		return ""
	}
	defer conn.Close()
	addr, ok := conn.LocalAddr().(*net.UDPAddr)
	if !ok || addr.IP == nil || addr.IP.IsLoopback() {
		return ""
	}
	return addr.IP.String()
}

func masterDialAddr(masterURL string) (string, error) {
	parsed, err := url.Parse(masterURL)
	if err != nil {
		return "", err
	}
	host := parsed.Host
	if host == "" {
		return "", fmt.Errorf("invalid master url")
	}
	if _, _, err := net.SplitHostPort(host); err != nil {
		port := "80"
		if parsed.Scheme == "https" {
			port = "443"
		}
		host = net.JoinHostPort(host, port)
	}
	return host, nil
}

func (s *Service) registerWithMaster(ctx context.Context, client *http.Client, masterURL, nodeName, addr string, stats model.Heartbeat) error {
	node := model.NodeInfo{
		ID: s.nodeID, Name: s.displayName(nodeName), Address: addr, Mode: model.ModeWorker,
		CPU: stats.CPU, Memory: stats.Memory, Disk: stats.Disk, Containers: stats.Containers,
		DockerHealthy: stats.DockerHealthy, DockerError: stats.DockerError,
		Labels: map[string]string{},
	}
	return s.postMaster(ctx, client, masterURL, "/api/nodes/register", node)
}

func (s *Service) heartbeatToMaster(ctx context.Context, client *http.Client, masterURL string, stats model.Heartbeat) error {
	return s.postMaster(ctx, client, masterURL, "/api/nodes/heartbeat", stats)
}

func (s *Service) localStats(ctx context.Context) model.Heartbeat {
	listCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	list, err := s.dockerRepo.ContainerList(listCtx, types.ContainerListOptions{All: true})
	return s.collectLocalStats(len(list), err)
}

func (s *Service) collectLocalStats(containers int, dockerErr error) model.Heartbeat {
	s.localStatsMu.Lock()
	defer s.localStatsMu.Unlock()
	stats := s.lastLocalStats
	stats.NodeID = s.nodeID
	healthy := dockerErr == nil
	stats.DockerHealthy = &healthy
	if !healthy {
		stats.DockerError = dockerErr.Error()
	} else {
		stats.DockerError = ""
		if cpu, err := tool.GetCPUUsage(); err == nil {
			stats.CPU = cpu
		}
		if mem, err := tool.GetMemoryUsage(); err == nil {
			stats.Memory = mem.Usage
		}
		if disk, err := tool.GetDiskUsage(); err == nil {
			stats.Disk = disk.Usage
		}
		stats.Containers = containers
	}
	s.lastLocalStats = stats
	s.updateLocalNode(stats)
	return stats
}

func (s *Service) postMaster(ctx context.Context, client *http.Client, masterURL, path string, body interface{}) error {
	payload, err := json.Marshal(body)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, masterURL+path, bytes.NewReader(payload))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Node-ID", s.nodeID)
	req.Header.Set("X-Node-Token", middleware.GenerateNodeRequestToken(s.nodeID, s.nodeSecret, http.MethodPost, path, ""))

	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		msg, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
		text := strings.TrimSpace(string(msg))
		if text == "" {
			text = resp.Status
		}
		return fmt.Errorf("%s %s", path, text)
	}
	return nil
}
