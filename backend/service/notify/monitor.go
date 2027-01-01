package notify

import (
	"context"
	"errors"
	"fmt"
	"log"
	"strings"
	"time"

	"rabbit-panel/internal/retry"
	"rabbit-panel/repository/sqlite"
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

	// Only local evaluators may enqueue precomputed alerts. Worker JSON cannot set this field.
	hostAlerts []pendingAlert
}

type pendingAlert struct {
	eventType string
	title     string
	content   string
}

type alertDelivery struct {
	event ContainerAlertEvent
	alert pendingAlert
	send  func(context.Context) error
}

const (
	showdocChannel = "Showdoc"
	webhookChannel = "Webhook"
)

func (s *Service) now() time.Time {
	if s.nowFunc != nil {
		return s.nowFunc()
	}
	return time.Now()
}

// MarkExpectedStop 标记由面板主动触发的停止/重启/删除操作，避免进程忽略 SIGTERM 被强杀（137）时误报异常退出。
func (s *Service) MarkExpectedStop(containerRef string) {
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

func (s *Service) consumeExpectedStopLocked(now time.Time, containerID, containerName string) bool {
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

// HandleEvent 根据当前通知规则同步评估和投递容器告警。
func (s *Service) HandleEvent(ctx context.Context, ev ContainerAlertEvent) {
	if s == nil {
		return
	}
	ev = normalizeAlertEvent(ev, s.now())
	s.dispatchEvent(ev, func(channel string, job alertDelivery) {
		_ = s.deliverAlert(ctx, channel, job.event, job.alert, job.send)
	})
}

// dispatchEvent evaluates the event and hands each channel its delivery without doing IO.
func (s *Service) dispatchEvent(ev ContainerAlertEvent, dispatch func(string, alertDelivery)) {
	if ev.ContainerName == "" && ev.ContainerID == "" {
		return
	}

	s.mu.RLock()
	cfg := s.config
	s.mu.RUnlock()

	alerts := ev.hostAlerts
	if len(alerts) == 0 {
		alerts = s.evaluateEvent(cfg, ev)
	}
	webhook := cfg.webhook()
	for _, alert := range alerts {
		if cfg.Enabled {
			dispatch(showdocChannel, alertDelivery{ev, alert, func(ctx context.Context) error {
				if strings.TrimSpace(cfg.Token) == "" {
					return fmt.Errorf("未配置 Showdoc Token")
				}
				return s.push(ctx, cfg.Token, alert.title, alert.content)
			}})
		}
		if webhook.Enabled {
			dispatch(webhookChannel, alertDelivery{ev, alert, func(ctx context.Context) error {
				return s.pushWebhook(ctx, webhook, ev, alert)
			}})
		}
	}
}

func (cfg NotifyConfig) cooldown() time.Duration {
	if cfg.CooldownMinutes <= 0 {
		return 10 * time.Minute
	}
	return time.Duration(cfg.CooldownMinutes) * time.Minute
}

func (s *Service) evaluateEvent(cfg NotifyConfig, ev ContainerAlertEvent) []pendingAlert {
	now := ev.Timestamp
	if now.IsZero() {
		now = s.now()
	}
	key := containerStateKey(ev.NodeID, ev.ContainerName, ev.ContainerID)
	inScope := (cfg.Enabled || cfg.webhook().Enabled) && matchesNotifyScope(cfg, ev.ContainerName)
	cooldown := cfg.cooldown()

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

func (s *Service) deliverAlert(ctx context.Context, channel string, ev ContainerAlertEvent, alert pendingAlert, send func(context.Context) error) error {
	return s.deliverAlertWithPolicy(ctx, channel, ev, alert, send, deliveryPolicy{attempts: 1})
}

func (s *Service) deliverAlertWithPolicy(ctx context.Context, channel string, ev ContainerAlertEvent, alert pendingAlert, send func(context.Context) error, policy deliveryPolicy) error {
	rec := &sqlite.NotifyAlertRecord{
		NodeID:        ev.NodeID,
		NodeName:      ev.NodeName,
		ContainerID:   shortID(ev.ContainerID),
		ContainerName: ev.ContainerName,
		EventType:     alert.eventType,
		Title:         alert.title,
		Content:       alert.content,
		CreatedAt:     ev.Timestamp,
	}

	// Keep legacy Showdoc titles unchanged. Channel labels in titles also work with historical schema/UI.
	if channel == webhookChannel {
		rec.Title = "[Webhook] " + rec.Title
	}
	err := sendWithRetry(ctx, send, policy)
	rec.Status = "sent"
	if err != nil {
		rec.Status = "failed"
		rec.ErrorMessage = err.Error()
		log.Printf("[Notify] %s 推送告警失败 (%s/%s %s): %v", channel, ev.NodeName, ev.ContainerName, alert.eventType, err)
	}

	s.mu.RLock()
	repo := s.alertRepo
	s.mu.RUnlock()
	if repo != nil {
		if _, err := repo.SaveNotifyAlert(rec); err != nil {
			log.Printf("[Notify] 保存告警历史失败: %v", err)
		}
	}
	return err
}

func sendWithRetry(ctx context.Context, send func(context.Context) error, policy deliveryPolicy) error {
	policy = policy.withDefaults()
	var err error
	for attempt := 0; attempt < policy.attempts; attempt++ {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		pushCtx, cancel := context.WithTimeout(ctx, policy.timeout)
		err = send(pushCtx)
		timedOut := errors.Is(pushCtx.Err(), context.DeadlineExceeded)
		cancel()
		var transient transientDeliveryError
		if err == nil || (!timedOut && !errors.As(err, &transient)) {
			return err
		}
		if attempt+1 < policy.attempts && !retry.Wait(ctx, policy.retryDelay) {
			return ctx.Err()
		}
	}
	return err
}

func (s *Service) ensureStateMapsLocked() {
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

func (s *Service) markAbnormalLocked(key, kind string) {
	if s.activeAbnormal[key] == nil {
		s.activeAbnormal[key] = make(map[string]bool)
	}
	s.activeAbnormal[key][kind] = true
}

func (s *Service) hasAbnormalLocked(key, kind string) bool {
	return s.activeAbnormal[key] != nil && s.activeAbnormal[key][kind]
}

func (s *Service) clearAbnormalLocked(key, kind string) bool {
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

func (s *Service) allowCooldownLocked(key, eventType string, now time.Time, cooldown time.Duration) bool {
	ck := key + "|" + eventType
	if last, ok := s.cooldowns[ck]; ok && now.Sub(last) < cooldown {
		return false
	}
	s.cooldowns[ck] = now
	return true
}

func (s *Service) pruneStateLocked(now time.Time) {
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
	if len(ev.hostAlerts) != 0 {
		ev.ContainerName = ev.NodeName
	} else {
		ev.ContainerName = strings.TrimPrefix(strings.TrimSpace(ev.ContainerName), "/")
	}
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
