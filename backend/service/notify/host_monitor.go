package notify

import (
	"context"
	"fmt"
	"log"
	"math"
	"strings"
	"time"
)

const (
	AlertEventHostCPU      = "host_cpu"
	AlertEventHostMemory   = "host_memory"
	AlertEventHostDisk     = "host_disk"
	AlertEventNodeOffline  = "node_offline"
	AlertEventHostRecovery = "host_recovery"
	AlertEventNodeOnline   = "node_online"

	hostRecoveryHysteresis = 5.0
)

type HostMetricSnapshot struct {
	NodeID    string
	NodeName  string
	CPU       float64
	Memory    float64
	Disk      float64
	Timestamp time.Time
}

type hostMetric struct {
	eventType string
	label     string
	enabled   bool
	threshold float64
	value     float64
}

func (rules HostAlertRules) metrics(snap HostMetricSnapshot) [3]hostMetric {
	return [3]hostMetric{
		{AlertEventHostCPU, "CPU", rules.CPUEnabled, rules.CPUThreshold, snap.CPU},
		{AlertEventHostMemory, "内存", rules.MemoryEnabled, rules.MemoryThreshold, snap.Memory},
		{AlertEventHostDisk, "磁盘", rules.DiskEnabled, rules.DiskThreshold, snap.Disk},
	}
}

// A new threshold must not inherit time spent above the previous one.
func (s *Service) resetChangedHostRules(prev, next NotifyConfig) {
	old, rules := prev.hostRulesWithDefaults(), next.hostRulesWithDefaults()
	disabled := !next.Enabled && !next.webhook().Enabled
	s.stateMu.Lock()
	defer s.stateMu.Unlock()
	if disabled || !rules.NodeOffline {
		clear(s.nodeOfflineAlerted)
		for token := range s.deliveryPolicy.pendingHostAlerts {
			if token.eventType == AlertEventNodeOffline || token.eventType == AlertEventNodeOnline {
				delete(s.deliveryPolicy.pendingHostAlerts, token)
			}
		}
	}
	before := old.metrics(HostMetricSnapshot{})
	for i, metric := range rules.metrics(HostMetricSnapshot{}) {
		if !disabled && before[i] == metric && old.SustainMinutes == rules.SustainMinutes {
			continue
		}
		suffix := "|" + metric.eventType
		for token, pending := range s.deliveryPolicy.pendingHostAlerts {
			if pending.key == pending.nodeID+suffix {
				delete(s.deliveryPolicy.pendingHostAlerts, token)
			}
		}
		for key := range s.hostBreachSince {
			if strings.HasSuffix(key, suffix) {
				delete(s.hostBreachSince, key)
			}
		}
		for key := range s.hostActiveAbnormal {
			if strings.HasSuffix(key, suffix) {
				delete(s.hostActiveAbnormal, key)
			}
		}
	}
}

type hostDeliveryMode uint8

const (
	hostSync hostDeliveryMode = iota
	hostAsync
)

type hostAlert struct {
	key string // Recovery shares an event type, but its state belongs to the original metric.
	pendingAlert
}

type hostReservation struct {
	nodeID string
	key    string
	// Recovery can be observed before admission even when recovery notices are off.
	resolved bool
}

func (s *Service) pendingHostAlertLocked(key, kind string) *hostReservation {
	for token, pending := range s.deliveryPolicy.pendingHostAlerts {
		if pending.key == key && token.eventType == kind {
			return pending
		}
	}
	return nil
}

// The FIFO consumer can order a recovery behind an unconfirmed alert.
// Synchronous delivery cannot overtake it.
func (s *Service) shouldRecoverHostAlertLocked(key, breach string, mode hostDeliveryMode) bool {
	active := s.hostActiveAbnormal
	if breach == AlertEventNodeOffline {
		active = s.nodeOfflineAlerted
	}
	pending := s.pendingHostAlertLocked(key, breach)
	if !s.config.Recovery {
		if pending != nil {
			pending.resolved = true
		}
		delete(active, key)
		return false
	}
	return active[key] || (mode == hostAsync && pending != nil && !pending.resolved)
}

func (s *Service) hostCooldownReadyLocked(key, kind string, now time.Time) bool {
	if s.pendingHostAlertLocked(key, kind) != nil {
		return false
	}
	last, ok := s.cooldowns[key+"|"+kind]
	return !ok || now.Sub(last) >= s.config.cooldown()
}

func (s *Service) acceptHostAlertsLocked(ev ContainerAlertEvent, mode hostDeliveryMode, alerts ...hostAlert) ContainerAlertEvent {
	if len(alerts) == 0 {
		return ContainerAlertEvent{}
	}
	for _, alert := range alerts {
		ev.hostAlerts = append(ev.hostAlerts, alert.pendingAlert)
	}
	if mode == hostSync {
		// Direct delivery has no bounded queue. Run network IO after unlocking.
		for _, alert := range alerts {
			s.commitHostAlertLocked(alert.key, alert.eventType, ev.Timestamp)
		}
		return ev
	}
	if err := s.EnqueueEvent(ev); err != nil {
		log.Printf("[Notify] 节点 %s 告警入队失败: %v", ev.NodeID, err)
		return ContainerAlertEvent{}
	}
	// The consumer must acquire stateMu before it can admit any of these jobs.
	if s.deliveryPolicy.pendingHostAlerts == nil {
		s.deliveryPolicy.pendingHostAlerts = make(map[*pendingAlert]*hostReservation)
	}
	for i, alert := range alerts {
		s.deliveryPolicy.pendingHostAlerts[&ev.hostAlerts[i]] = &hostReservation{nodeID: ev.NodeID, key: alert.key}
	}
	return ev
}

func (s *Service) admitHostAlert(token *pendingAlert, at time.Time, jobs []channelDelivery) {
	s.stateMu.Lock()
	defer s.stateMu.Unlock()
	pending := s.deliveryPolicy.pendingHostAlerts[token]
	if pending == nil {
		return // Rules changed or the Worker was forgotten while queued.
	}
	delete(s.deliveryPolicy.pendingHostAlerts, token)
	key, kind := pending.key, token.eventType
	// A recovery queued behind a pending breach must not outlive a rejected breach.
	if kind == AlertEventNodeOnline && !s.nodeOfflineAlerted[key] ||
		kind == AlertEventHostRecovery && !s.hostActiveAbnormal[key] {
		return
	}
	accepted := false
	for _, delivery := range jobs {
		if enqueueDelivery(delivery.queue, delivery.channel, delivery.job) {
			accepted = true
		}
	}
	if !accepted {
		return
	}
	if pending.resolved {
		s.cooldowns[key+"|"+kind] = at
		return
	}
	s.commitHostAlertLocked(key, kind, at)
}

func (s *Service) commitHostAlertLocked(key, kind string, at time.Time) {
	s.cooldowns[key+"|"+kind] = at
	switch kind {
	case AlertEventNodeOffline:
		s.nodeOfflineAlerted[key] = true
	case AlertEventNodeOnline:
		delete(s.nodeOfflineAlerted, key)
	case AlertEventHostRecovery:
		delete(s.hostActiveAbnormal, key)
	default:
		s.hostActiveAbnormal[key] = true
	}
}

func (s *Service) HandleHostMetrics(ctx context.Context, snap HostMetricSnapshot) {
	if ev := s.evaluateHostMetrics(snap, hostSync); len(ev.hostAlerts) != 0 {
		s.HandleEvent(ctx, ev)
	}
}

func (s *Service) HandleHostMetricsAsync(snap HostMetricSnapshot) {
	s.evaluateHostMetrics(snap, hostAsync)
}

func (s *Service) evaluateHostMetrics(snap HostMetricSnapshot, mode hostDeliveryMode) ContainerAlertEvent {
	if s == nil {
		return ContainerAlertEvent{}
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	cfg := s.config
	if cfg.HostRules == nil || (!cfg.Enabled && !cfg.webhook().Enabled) {
		return ContainerAlertEvent{}
	}
	ev := normalizeAlertEvent(ContainerAlertEvent{NodeID: snap.NodeID, NodeName: snap.NodeName, Timestamp: snap.Timestamp}, s.now())
	s.stateMu.Lock()
	defer s.stateMu.Unlock()
	s.ensureHostStateLocked()
	var alerts []hostAlert
	for _, metric := range cfg.HostRules.metrics(snap) {
		if !metric.enabled || metric.value < 0 || math.IsNaN(metric.value) || math.IsInf(metric.value, 0) {
			continue
		}
		alert := s.evaluateMetricLocked(cfg, ev, metric, mode)
		if alert.eventType != "" {
			alerts = append(alerts, alert)
		}
	}
	return s.acceptHostAlertsLocked(ev, mode, alerts...)
}

func (s *Service) evaluateMetricLocked(cfg NotifyConfig, ev ContainerAlertEvent, metric hostMetric, mode hostDeliveryMode) hostAlert {
	key := ev.NodeID + "|" + metric.eventType
	now := ev.Timestamp
	minutes := cfg.HostRules.SustainMinutes
	kind, state := metric.eventType, "使用率过高"
	if metric.value >= metric.threshold {
		since, ok := s.hostBreachSince[key]
		if !ok {
			s.hostBreachSince[key] = now
			return hostAlert{}
		}
		if now.Sub(since) < time.Duration(minutes)*time.Minute {
			return hostAlert{}
		}
	} else {
		delete(s.hostBreachSince, key)
		if metric.value >= math.Max(0, metric.threshold-hostRecoveryHysteresis) {
			return hostAlert{}
		}
		if !s.shouldRecoverHostAlertLocked(key, metric.eventType, mode) {
			return hostAlert{}
		}
		kind, state = AlertEventHostRecovery, "使用率已恢复"
	}
	// Use a separate cooldown for each metric, including its recovery.
	if !s.hostCooldownReadyLocked(key, kind, now) {
		return hostAlert{}
	}
	return hostAlert{key: key, pendingAlert: pendingAlert{
		eventType: kind,
		title:     fmt.Sprintf("[%s%s] %s", metric.label, state, ev.NodeName),
		content: fmt.Sprintf("节点：%s\n%s%s，当前 %.2f%%，告警阈值 %.2f%%，持续时间要求 %d 分钟。\n时间：%s",
			ev.NodeName, metric.label, state, metric.value, metric.threshold, minutes, now.Local().Format(time.DateTime)),
	}}
}

func (s *Service) HandleNodeStatus(ctx context.Context, nodeID, nodeName string, online bool, lastSeen time.Time) {
	if ev := s.evaluateNodeStatus(nodeID, nodeName, online, lastSeen, hostSync); len(ev.hostAlerts) != 0 {
		s.HandleEvent(ctx, ev)
	}
}

func (s *Service) HandleNodeStatusAsync(nodeID, nodeName string, online bool, lastSeen time.Time) {
	s.evaluateNodeStatus(nodeID, nodeName, online, lastSeen, hostAsync)
}

func (s *Service) evaluateNodeStatus(nodeID, nodeName string, online bool, lastSeen time.Time, mode hostDeliveryMode) ContainerAlertEvent {
	nodeID = strings.TrimSpace(nodeID)
	if s == nil || nodeID == "" || strings.EqualFold(nodeID, "master") {
		return ContainerAlertEvent{}
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	cfg := s.config
	if cfg.HostRules == nil || (!cfg.Enabled && !cfg.webhook().Enabled) {
		return ContainerAlertEvent{}
	}
	ev := normalizeAlertEvent(ContainerAlertEvent{NodeID: nodeID, NodeName: nodeName}, s.now())
	s.stateMu.Lock()
	defer s.stateMu.Unlock()
	s.ensureHostStateLocked()
	wasOnline, known := s.nodeKnown[nodeID]
	s.nodeKnown[nodeID] = online
	if !online && (!known || wasOnline) {
		// Missing heartbeats do not count towards sustained resource usage.
		for _, metric := range cfg.HostRules.metrics(HostMetricSnapshot{}) {
			delete(s.hostBreachSince, nodeID+"|"+metric.eventType)
		}
	}
	if !cfg.HostRules.NodeOffline {
		return ev
	}
	var kind, state string
	switch {
	case !online && !s.nodeOfflineAlerted[nodeID]:
		kind, state = AlertEventNodeOffline, "离线"
	case online && s.shouldRecoverHostAlertLocked(nodeID, AlertEventNodeOffline, mode):
		kind, state = AlertEventNodeOnline, "恢复在线"
	default:
		return ev
	}
	if !s.hostCooldownReadyLocked(nodeID, kind, ev.Timestamp) {
		return ev
	}
	seen := "未知"
	if !lastSeen.IsZero() {
		seen = lastSeen.Local().Format(time.DateTime)
	}
	alert := hostAlert{key: nodeID, pendingAlert: pendingAlert{
		eventType: kind,
		title:     fmt.Sprintf("[节点%s] %s", state, ev.NodeName),
		content:   fmt.Sprintf("Worker 节点 %s（%s）已%s。\n最后心跳：%s\n检测时间：%s", ev.NodeName, nodeID, state, seen, ev.Timestamp.Local().Format(time.DateTime)),
	}}
	return s.acceptHostAlertsLocked(ev, mode, alert)
}

func (s *Service) ensureHostStateLocked() {
	if s.hostBreachSince == nil {
		s.hostBreachSince = make(map[string]time.Time)
		s.hostActiveAbnormal = make(map[string]bool)
		s.nodeKnown = make(map[string]bool)
		s.nodeOfflineAlerted = make(map[string]bool)
	}
	if s.cooldowns == nil {
		s.cooldowns = make(map[string]time.Time)
	}
}

// ForgetNode removes alert state before a deleted Worker can re-register.
func (s *Service) ForgetNode(nodeID string) {
	if s == nil || nodeID == "" {
		return
	}
	s.stateMu.Lock()
	defer s.stateMu.Unlock()
	for token, pending := range s.deliveryPolicy.pendingHostAlerts {
		if pending.nodeID == nodeID {
			delete(s.deliveryPolicy.pendingHostAlerts, token)
		}
	}
	delete(s.nodeKnown, nodeID)
	delete(s.nodeOfflineAlerted, nodeID)
	for _, metric := range (HostAlertRules{}).metrics(HostMetricSnapshot{}) {
		key := nodeID + "|" + metric.eventType
		delete(s.hostBreachSince, key)
		delete(s.hostActiveAbnormal, key)
		delete(s.cooldowns, key+"|"+metric.eventType)
		delete(s.cooldowns, key+"|"+AlertEventHostRecovery)
	}
	delete(s.cooldowns, nodeID+"|"+AlertEventNodeOffline)
	delete(s.cooldowns, nodeID+"|"+AlertEventNodeOnline)
	forgetNodeContainers(s.cooldowns, nodeID)
	forgetNodeContainers(s.dieHistory, nodeID)
	forgetNodeContainers(s.lastDieAt, nodeID)
	forgetNodeContainers(s.recentOOM, nodeID)
	forgetNodeContainers(s.activeAbnormal, nodeID)
}

func forgetNodeContainers[T any](entries map[string]T, nodeID string) {
	prefix := nodeID + "/"
	for key := range entries {
		if strings.HasPrefix(key, prefix) {
			delete(entries, key)
		}
	}
}
