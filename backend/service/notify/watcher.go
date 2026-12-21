package notify

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/docker/docker/api/types"
	"github.com/docker/docker/api/types/events"
	"github.com/docker/docker/api/types/filters"

	"rabbit-panel/internal/retry"
	"rabbit-panel/middleware"
	model "rabbit-panel/model/node"
	dockerrepo "rabbit-panel/repository/docker"
	"rabbit-panel/service/node"
)

// ContainerEventWatcher 持续订阅本机 Docker 容器事件：
// Master 模式直接送入 Service；Worker 模式通过 v2 节点认证上报给 Master 统一处理与落库。
type ContainerEventWatcher struct {
	dockerRepo dockerrepo.Repository
	notifySvc  *Service
	mode       string
	nodeID     string
	nodeName   string
	masterURL  string
	nodeSecret string

	mu     sync.Mutex
	cancel context.CancelFunc
	wg     sync.WaitGroup
}

// NewContainerEventWatcher 创建容器异常事件监听器。
func NewContainerEventWatcher(
	dockerRepo dockerrepo.Repository,
	notifySvc *Service,
	mode, nodeID, nodeName, masterURL, nodeScheme, nodeSecret string,
) *ContainerEventWatcher {
	masterURL = strings.TrimRight(strings.TrimSpace(masterURL), "/")
	if masterURL != "" && !strings.Contains(masterURL, "://") {
		if nodeScheme == "https" {
			masterURL = "https://" + masterURL
		} else {
			masterURL = "http://" + masterURL
		}
	}
	nodeName = strings.TrimSpace(nodeName)
	if nodeName == "" {
		if mode == model.ModeMaster {
			nodeName = node.LocalMasterName()
		} else {
			nodeName = nodeID
		}
	}
	return &ContainerEventWatcher{
		dockerRepo: dockerRepo,
		notifySvc:  notifySvc,
		mode:       mode,
		nodeID:     nodeID,
		nodeName:   nodeName,
		masterURL:  masterURL,
		nodeSecret: nodeSecret,
	}
}

// Start 启动 Docker 容器事件监听与异步分发协程。
func (w *ContainerEventWatcher) Start(parentCtx context.Context) {
	if w == nil || w.dockerRepo == nil {
		return
	}
	if w.mode == model.ModeWorker && w.masterURL == "" {
		return
	}
	if parentCtx == nil {
		parentCtx = context.Background()
	}

	w.mu.Lock()
	if w.cancel != nil {
		w.mu.Unlock()
		return
	}
	ctx, cancel := context.WithCancel(parentCtx)
	w.cancel = cancel
	w.wg.Add(2)
	w.mu.Unlock()

	queue := make(chan ContainerAlertEvent, 64)

	go func() {
		defer w.wg.Done()
		w.dispatchLoop(ctx, queue)
	}()
	go func() {
		defer w.wg.Done()
		defer close(queue)
		w.watchLoop(ctx, queue)
	}()
}

// Stop 优雅停止容器事件监听器，等待协程退出。
func (w *ContainerEventWatcher) Stop(ctx context.Context) {
	if w == nil {
		return
	}
	w.mu.Lock()
	cancel := w.cancel
	w.cancel = nil
	w.mu.Unlock()
	if cancel != nil {
		cancel()
	}
	done := make(chan struct{})
	go func() {
		w.wg.Wait()
		close(done)
	}()
	select {
	case <-done:
	case <-ctx.Done():
	}
}

func (w *ContainerEventWatcher) watchLoop(ctx context.Context, queue chan<- ContainerAlertEvent) {
	backoff := time.Second
	eventFilters := filters.NewArgs(filters.Arg("type", "container"))

	for {
		if ctx.Err() != nil {
			return
		}
		streamCtx, streamCancel := context.WithCancel(ctx)
		msgCh, errCh := w.dockerRepo.Events(streamCtx, types.EventsOptions{Filters: eventFilters})

		connected := false
		for {
			select {
			case <-ctx.Done():
				streamCancel()
				return
			case msg, ok := <-msgCh:
				if !ok {
					streamCancel()
					goto reconnect
				}
				connected = true
				backoff = time.Second
				ev, relevant := w.convertDockerEvent(msg)
				if !relevant {
					continue
				}
				select {
				case queue <- ev:
				default:
					log.Printf("[Notify] 事件队列已满，丢弃容器事件 %s (%s)", ev.ContainerName, ev.Action)
				}
			case err, ok := <-errCh:
				streamCancel()
				if !ok || ctx.Err() != nil {
					if ctx.Err() != nil {
						return
					}
					goto reconnect
				}
				if err != nil {
					log.Printf("[Notify] Docker 事件流中断，%v 后重连: %v", backoff, err)
				}
				goto reconnect
			}
		}

	reconnect:
		if connected {
			backoff = time.Second
		}
		if !retry.Wait(ctx, backoff) {
			return
		}
		if backoff < 15*time.Second {
			backoff *= 2
		}
	}
}

func (w *ContainerEventWatcher) dispatchLoop(ctx context.Context, queue <-chan ContainerAlertEvent) {
	var httpClient *http.Client
	if w.mode == model.ModeWorker {
		httpClient = node.NewNodeHTTPClient(8 * time.Second)
	}

	for ev := range queue {
		if ctx.Err() != nil {
			return
		}
		if w.mode == model.ModeWorker {
			// Worker 侧先过滤本机手动停止事件，减少无意义的跨节点请求
			if ev.Action == "die" && !ev.OOMKilled && w.notifySvc != nil {
				w.notifySvc.stateMu.Lock()
				expected := w.notifySvc.consumeExpectedStopLocked(w.notifySvc.now(), ev.ContainerID, ev.ContainerName)
				w.notifySvc.stateMu.Unlock()
				if expected {
					continue
				}
			}
			if err := w.reportToMaster(ctx, httpClient, ev); err != nil && ctx.Err() == nil {
				log.Printf("[Notify] 上报容器事件到 Master 失败 (%s %s): %v", ev.ContainerName, ev.Action, err)
			}
			continue
		}
		if w.notifySvc != nil {
			if err := w.notifySvc.EnqueueEvent(ev); err != nil {
				log.Printf("[Notify] 本机事件入队失败 (%s %s): %v", ev.ContainerName, ev.Action, err)
			}
		}
	}
}

func (w *ContainerEventWatcher) convertDockerEvent(msg events.Message) (ContainerAlertEvent, bool) {
	action := normalizeDockerEventAction(string(msg.Action), msg.Actor.Attributes)
	if action == "" {
		return ContainerAlertEvent{}, false
	}

	exitCode := 0
	if rawCode := strings.TrimSpace(msg.Actor.Attributes["exitCode"]); rawCode != "" {
		if parsed, err := strconv.Atoi(rawCode); err == nil {
			exitCode = parsed
		}
	}

	ts := time.Now()
	if msg.TimeNano > 0 {
		ts = time.Unix(0, msg.TimeNano)
	} else if msg.Time > 0 {
		ts = time.Unix(msg.Time, 0)
	}

	return ContainerAlertEvent{
		NodeID:        w.nodeID,
		NodeName:      w.nodeName,
		ContainerID:   msg.Actor.ID,
		ContainerName: strings.TrimPrefix(strings.TrimSpace(msg.Actor.Attributes["name"]), "/"),
		Image:         strings.TrimSpace(msg.Actor.Attributes["image"]),
		Action:        action,
		ExitCode:      exitCode,
		Timestamp:     ts,
	}, true
}

func normalizeDockerEventAction(raw string, attrs map[string]string) string {
	action := strings.ToLower(strings.TrimSpace(raw))
	switch {
	case action == "die", action == "oom", action == "start":
		return action
	case action == "health_status: unhealthy":
		return "health_status: unhealthy"
	case action == "health_status: healthy":
		return "health_status: healthy"
	case action == "health_status":
		switch strings.ToLower(strings.TrimSpace(attrs["health_status"])) {
		case "unhealthy":
			return "health_status: unhealthy"
		case "healthy":
			return "health_status: healthy"
		}
	}
	return ""
}

func (w *ContainerEventWatcher) reportToMaster(ctx context.Context, client *http.Client, ev ContainerAlertEvent) error {
	payload, err := json.Marshal(ev)
	if err != nil {
		return err
	}
	const path = "/api/nodes/events"
	reqCtx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(reqCtx, http.MethodPost, w.masterURL+path, bytes.NewReader(payload))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Node-ID", w.nodeID)
	req.Header.Set("X-Node-Token", middleware.GenerateNodeRequestToken(w.nodeID, w.nodeSecret, http.MethodPost, path, ""))

	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		msg, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
		return fmt.Errorf("HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(msg)))
	}
	return nil
}
