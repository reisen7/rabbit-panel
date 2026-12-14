package service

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

	"rabbit-panel/middleware"
	"rabbit-panel/model"
	"rabbit-panel/repository"
)

const (
	AlertEventExitNonZero  = "exit_nonzero"
	AlertEventUnhealthy    = "unhealthy"
	AlertEventRestartStorm = "restart_storm"
	AlertEventRecovery     = "recovery"

	restartStormWindow    = 5 * time.Minute
	restartStormThreshold = 3
	expectedStopTTL       = 20 * time.Second
	oomCorrelationTTL     = 15 * time.Second
)

// ContainerAlertEvent 是容器异常监控的统一事件结构，本机监听与 Worker→Master 上报共用。
type ContainerAlertEvent struct {
	NodeID        string    `json:"node_id"`
	NodeName      string    `json:"node_name"`
	ContainerID   string    `json:"container_id"`
	ContainerName string    `json:"container_name"`
	Image         string    `json:"image,omitempty"`
	Action        string    `json:"action"` // die | oom | health_status: unhealthy | health_status: healthy | start
	ExitCode      int       `json:"exit_code"`
	OOMKilled     bool      `json:"oom_killed"`
	Timestamp     time.Time `json:"timestamp"`
}

type pendingAlert struct {
	eventType string
	title     string
	content   string
}

func (s *NotifyService) now() time.Time {
	if s.nowFunc != nil {
		return s.nowFunc()
	}
	return time.Now()
}

// MarkExpectedStop 标记由面板主动触发的停止/重启/删除操作，避免进程忽略 SIGTERM 被强杀（137）时误报异常退出。
func (s *NotifyService) MarkExpectedStop(containerRef string) {
	if s == nil {
		return
	}
	ref := normalizeContainerRef(containerRef)
	if ref == "" {
		return
	}
	s.stateMu.Lock()
	defer s.stateMu.Unlock()
	if s.expectedStops == nil {
		s.expectedStops = make(map[string]time.Time)
	}
	now := s.now()
	s.expectedStops[ref] = now.Add(expectedStopTTL)
	if len(ref) > 12 {
		s.expectedStops[ref[:12]] = now.Add(expectedStopTTL)
	}
}

func (s *NotifyService) consumeExpectedStopLocked(now time.Time, containerID, containerName string) bool {
	if len(s.expectedStops) == 0 {
		return false
	}
	matched := false
	for _, raw := range []string{containerID, shortID(containerID), containerName} {
		ref := normalizeContainerRef(raw)
		if ref == "" {
			continue
		}
		if until, ok := s.expectedStops[ref]; ok {
			delete(s.expectedStops, ref)
			if !now.After(until) {
				matched = true
			}
		}
	}
	return matched
}

// HandleEvent 根据当前通知规则评估容器事件，必要时推送 Showdoc 并落库告警历史。
func (s *NotifyService) HandleEvent(ctx context.Context, ev ContainerAlertEvent) {
	if s == nil {
		return
	}
	ev = normalizeAlertEvent(ev, s.now())
	if ev.ContainerName == "" && ev.ContainerID == "" {
		return
	}

	s.mu.RLock()
	cfg := s.config
	s.mu.RUnlock()

	alerts := s.evaluateEvent(cfg, ev)
	for _, alert := range alerts {
		s.deliverAlert(ctx, cfg.Token, ev, alert)
	}
}

func (s *NotifyService) evaluateEvent(cfg NotifyConfig, ev ContainerAlertEvent) []pendingAlert {
	now := ev.Timestamp
	if now.IsZero() {
		now = s.now()
	}
	key := containerStateKey(ev.NodeID, ev.ContainerName, ev.ContainerID)
	inScope := cfg.Enabled && matchesNotifyScope(cfg, ev.ContainerName)
	cooldown := time.Duration(cfg.CooldownMinutes) * time.Minute
	if cooldown <= 0 {
		cooldown = 10 * time.Minute
	}

	s.stateMu.Lock()
	defer s.stateMu.Unlock()
	s.ensureStateMapsLocked()
	s.pruneStateLocked(now)

	var out []pendingAlert

	switch ev.Action {
	case "oom":
		s.recentOOM[key] = now
		return nil

	case "die":
		if oomAt, ok := s.recentOOM[key]; ok {
			delete(s.recentOOM, key)
			if now.Sub(oomAt) <= oomCorrelationTTL {
				ev.OOMKilled = true
			}
		}

		// 若为用户在面板主动停止/重启/删除且非 OOM，忽略本次退出
		if !ev.OOMKilled && s.consumeExpectedStopLocked(now, ev.ContainerID, ev.ContainerName) {
			return nil
		}

		s.lastDieAt[key] = now

		// 记录 5 分钟窗口内的退出次数用于识别频繁重启风暴
		cutoff := now.Add(-restartStormWindow)
		hist := s.dieHistory[key]
		kept := hist[:0]
		for _, ts := range hist {
			if ts.After(cutoff) {
				kept = append(kept, ts)
			}
		}
		kept = append(kept, now)
		s.dieHistory[key] = kept

		if !inScope {
			return nil
		}

		if cfg.ExitNonZero && (ev.ExitCode != 0 || ev.OOMKilled) {
			s.markAbnormalLocked(key, AlertEventExitNonZero)
			if s.allowCooldownLocked(key, AlertEventExitNonZero, now, cooldown) {
				title, content := formatExitAlert(ev)
				out = append(out, pendingAlert{
					eventType: AlertEventExitNonZero,
					title:     title,
					content:   content,
				})
			}
		}

		if cfg.RestartStorm && len(kept) >= restartStormThreshold {
			s.markAbnormalLocked(key, AlertEventRestartStorm)
			if s.allowCooldownLocked(key, AlertEventRestartStorm, now, cooldown) {
				title, content := formatRestartStormAlert(ev, len(kept))
				out = append(out, pendingAlert{
					eventType: AlertEventRestartStorm,
					title:     title,
					content:   content,
				})
			}
		}

	case "health_status: unhealthy":
		if !inScope || !cfg.Unhealthy {
			return nil
		}
		s.markAbnormalLocked(key, AlertEventUnhealthy)
		if s.allowCooldownLocked(key, AlertEventUnhealthy, now, cooldown) {
			title, content := formatUnhealthyAlert(ev)
			out = append(out, pendingAlert{
				eventType: AlertEventUnhealthy,
				title:     title,
				content:   content,
			})
		}

	case "health_status: healthy":
		wasUnhealthy := s.clearAbnormalLocked(key, AlertEventUnhealthy)
		if !wasUnhealthy || !inScope || !cfg.Recovery {
			return nil
		}
		if s.allowCooldownLocked(key, AlertEventRecovery, now, cooldown) {
			title, content := formatRecoveryAlert(ev, "健康检查已恢复正常")
			out = append(out, pendingAlert{
				eventType: AlertEventRecovery,
				title:     title,
				content:   content,
			})
		}

	case "start":
		hasExit := s.hasAbnormalLocked(key, AlertEventExitNonZero)
		hasStorm := s.hasAbnormalLocked(key, AlertEventRestartStorm)
		if !hasExit && !hasStorm {
			return nil
		}
		// 处于崩溃循环中（刚退出几秒内即被 Docker 自动拉起）时不误报「已恢复」
		if lastDie, ok := s.lastDieAt[key]; ok && s.recoveryMinQuiet > 0 && now.Sub(lastDie) < s.recoveryMinQuiet {
			return nil
		}
		s.clearAbnormalLocked(key, AlertEventExitNonZero)
		s.clearAbnormalLocked(key, AlertEventRestartStorm)
		if !inScope || !cfg.Recovery {
			return nil
		}
		if s.allowCooldownLocked(key, AlertEventRecovery, now, cooldown) {
			title, content := formatRecoveryAlert(ev, "容器已重新启动运行")
			out = append(out, pendingAlert{
				eventType: AlertEventRecovery,
				title:     title,
				content:   content,
			})
		}
	}

	return out
}

func (s *NotifyService) deliverAlert(ctx context.Context, token string, ev ContainerAlertEvent, alert pendingAlert) {
	rec := &repository.NotifyAlertRecord{
		NodeID:        ev.NodeID,
		NodeName:      ev.NodeName,
		ContainerID:   shortID(ev.ContainerID),
		ContainerName: ev.ContainerName,
		EventType:     alert.eventType,
		Title:         alert.title,
		Content:       alert.content,
		CreatedAt:     ev.Timestamp,
	}

	if strings.TrimSpace(token) == "" {
		rec.Status = "failed"
		rec.ErrorMessage = "未配置 Showdoc Token"
	} else {
		pushCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
		err := s.push(pushCtx, token, alert.title, alert.content)
		cancel()
		if err != nil {
			rec.Status = "failed"
			rec.ErrorMessage = err.Error()
			log.Printf("[Notify] 推送告警失败 (%s/%s %s): %v", ev.NodeName, ev.ContainerName, alert.eventType, err)
		} else {
			rec.Status = "sent"
			log.Printf("[Notify] 已推送告警 (%s/%s %s)", ev.NodeName, ev.ContainerName, alert.eventType)
		}
	}

	s.mu.RLock()
	repo := s.alertRepo
	s.mu.RUnlock()
	if repo != nil {
		if _, err := repo.SaveNotifyAlert(rec); err != nil {
			log.Printf("[Notify] 保存告警历史失败: %v", err)
		}
	}
}

func (s *NotifyService) ensureStateMapsLocked() {
	if s.cooldowns == nil {
		s.cooldowns = make(map[string]time.Time)
	}
	if s.dieHistory == nil {
		s.dieHistory = make(map[string][]time.Time)
	}
	if s.lastDieAt == nil {
		s.lastDieAt = make(map[string]time.Time)
	}
	if s.recentOOM == nil {
		s.recentOOM = make(map[string]time.Time)
	}
	if s.expectedStops == nil {
		s.expectedStops = make(map[string]time.Time)
	}
	if s.activeAbnormal == nil {
		s.activeAbnormal = make(map[string]map[string]bool)
	}
}

func (s *NotifyService) markAbnormalLocked(key, kind string) {
	if s.activeAbnormal[key] == nil {
		s.activeAbnormal[key] = make(map[string]bool)
	}
	s.activeAbnormal[key][kind] = true
}

func (s *NotifyService) hasAbnormalLocked(key, kind string) bool {
	return s.activeAbnormal[key] != nil && s.activeAbnormal[key][kind]
}

func (s *NotifyService) clearAbnormalLocked(key, kind string) bool {
	flags := s.activeAbnormal[key]
	if flags == nil || !flags[kind] {
		return false
	}
	delete(flags, kind)
	if len(flags) == 0 {
		delete(s.activeAbnormal, key)
	}
	return true
}

func (s *NotifyService) allowCooldownLocked(key, eventType string, now time.Time, cooldown time.Duration) bool {
	ck := key + "|" + eventType
	if last, ok := s.cooldowns[ck]; ok && now.Sub(last) < cooldown {
		return false
	}
	s.cooldowns[ck] = now
	return true
}

func (s *NotifyService) pruneStateLocked(now time.Time) {
	for k, until := range s.expectedStops {
		if now.After(until) {
			delete(s.expectedStops, k)
		}
	}
	for k, at := range s.recentOOM {
		if now.Sub(at) > time.Minute {
			delete(s.recentOOM, k)
		}
	}
	if len(s.cooldowns) > 1000 {
		for k, at := range s.cooldowns {
			if now.Sub(at) > 24*time.Hour {
				delete(s.cooldowns, k)
			}
		}
	}
	if len(s.dieHistory) > 1000 {
		cutoff := now.Add(-restartStormWindow)
		for k, list := range s.dieHistory {
			if len(list) == 0 || list[len(list)-1].Before(cutoff) {
				delete(s.dieHistory, k)
				delete(s.lastDieAt, k)
			}
		}
	}
}

func matchesNotifyScope(cfg NotifyConfig, containerName string) bool {
	if cfg.AllContainers {
		return true
	}
	target := strings.TrimPrefix(strings.TrimSpace(containerName), "/")
	if target == "" {
		return false
	}
	for _, name := range cfg.Containers {
		if strings.TrimPrefix(strings.TrimSpace(name), "/") == target {
			return true
		}
	}
	return false
}

func normalizeAlertEvent(ev ContainerAlertEvent, fallbackNow time.Time) ContainerAlertEvent {
	ev.NodeID = strings.TrimSpace(ev.NodeID)
	ev.NodeName = strings.TrimSpace(ev.NodeName)
	if ev.NodeName == "" {
		ev.NodeName = ev.NodeID
	}
	if ev.NodeName == "" {
		ev.NodeName = "local"
	}
	ev.ContainerID = strings.TrimSpace(ev.ContainerID)
	ev.ContainerName = strings.TrimPrefix(strings.TrimSpace(ev.ContainerName), "/")
	if ev.ContainerName == "" {
		ev.ContainerName = shortID(ev.ContainerID)
	}
	ev.Action = strings.ToLower(strings.TrimSpace(ev.Action))
	if ev.Timestamp.IsZero() {
		ev.Timestamp = fallbackNow
	}
	return ev
}

func normalizeContainerRef(ref string) string {
	return strings.TrimPrefix(strings.TrimSpace(ref), "/")
}

func shortID(id string) string {
	id = strings.TrimSpace(id)
	if len(id) > 12 {
		return id[:12]
	}
	return id
}

func containerStateKey(nodeID, containerName, containerID string) string {
	name := containerName
	if name == "" {
		name = shortID(containerID)
	}
	return nodeID + "/" + name
}

func formatExitAlert(ev ContainerAlertEvent) (string, string) {
	label := "异常退出"
	reason := fmt.Sprintf("非零退出码 `%d`", ev.ExitCode)
	if ev.OOMKilled {
		label = "OOM 异常退出"
		reason = fmt.Sprintf("内存溢出被系统终止 (OOMKilled, 退出码 `%d`)", ev.ExitCode)
	}
	title := fmt.Sprintf("[%s] %s / %s", label, ev.NodeName, ev.ContainerName)
	content := formatAlertMarkdown(ev, reason)
	return title, content
}

func formatUnhealthyAlert(ev ContainerAlertEvent) (string, string) {
	title := fmt.Sprintf("[健康检查失败] %s / %s", ev.NodeName, ev.ContainerName)
	content := formatAlertMarkdown(ev, "容器健康检查状态变为 `unhealthy`")
	return title, content
}

func formatRestartStormAlert(ev ContainerAlertEvent, count int) (string, string) {
	title := fmt.Sprintf("[频繁重启] %s / %s", ev.NodeName, ev.ContainerName)
	reason := fmt.Sprintf("5 分钟内异常退出/重启已达 `%d` 次（最近退出码 `%d`）", count, ev.ExitCode)
	content := formatAlertMarkdown(ev, reason)
	return title, content
}

func formatRecoveryAlert(ev ContainerAlertEvent, detail string) (string, string) {
	title := fmt.Sprintf("[恢复正常] %s / %s", ev.NodeName, ev.ContainerName)
	content := formatAlertMarkdown(ev, detail)
	return title, content
}

func formatAlertMarkdown(ev ContainerAlertEvent, detail string) string {
	var b strings.Builder
	fmt.Fprintf(&b, "- **节点**：`%s`\n", ev.NodeName)
	fmt.Fprintf(&b, "- **容器**：`%s`", ev.ContainerName)
	if sid := shortID(ev.ContainerID); sid != "" {
		fmt.Fprintf(&b, " (`%s`)", sid)
	}
	b.WriteString("\n")
	if ev.Image != "" {
		fmt.Fprintf(&b, "- **镜像**：`%s`\n", ev.Image)
	}
	fmt.Fprintf(&b, "- **详情**：%s\n", detail)
	fmt.Fprintf(&b, "- **时间**：%s", ev.Timestamp.Local().Format("2006-01-02 15:04:05"))
	return b.String()
}

// ContainerEventWatcher 持续订阅本机 Docker 容器事件：
// Master 模式直接送入 NotifyService；Worker 模式通过 v2 节点认证上报给 Master 统一处理与落库。
type ContainerEventWatcher struct {
	dockerRepo repository.IDockerRepository
	notifySvc  *NotifyService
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
	dockerRepo repository.IDockerRepository,
	notifySvc *NotifyService,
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
			nodeName = localMasterName()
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
	w.mu.Unlock()

	queue := make(chan ContainerAlertEvent, 64)

	w.wg.Add(2)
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
		if !sleepCtx(ctx, backoff) {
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
		httpClient = NewNodeHTTPClient(8 * time.Second)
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
			w.notifySvc.HandleEvent(ctx, ev)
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
