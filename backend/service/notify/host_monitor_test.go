package notify

import (
	"context"
	"encoding/json"
	"math"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"rabbit-panel/repository/sqlite"
	"rabbit-panel/service/system"
)

func TestLegacyHostRulesDefaultToOptInAndSurviveOlderClients(t *testing.T) {
	s := &Service{path: filepath.Join(t.TempDir(), "notify.json")}
	if err := os.WriteFile(s.path, []byte(`{"enabled":true,"cooldown_minutes":6}`), 0600); err != nil {
		t.Fatal(err)
	}
	if err := s.load(); err != nil {
		t.Fatal(err)
	}
	defaults := HostAlertRules{CPUThreshold: 90, MemoryThreshold: 90, DiskThreshold: 85, SustainMinutes: 2}
	for _, cfg := range []NotifyConfig{defaultNotifyConfig(), publicNotifyConfig(NotifyConfig{}), s.config, s.Settings()} {
		if cfg.HostRules == nil || *cfg.HostRules != defaults {
			t.Fatalf("default rules = %+v", cfg.HostRules)
		}
	}
	cfg := s.Settings()
	cfg.HostRules.CPUEnabled = true
	cfg.HostRules.NodeOffline = true
	cfg.HostRules.CPUThreshold = 96.5
	want := *cfg.HostRules
	saved, err := s.Save(cfg)
	if err != nil {
		t.Fatal(err)
	}
	saved.HostRules.NodeOffline = false
	cfg.HostRules.CPUThreshold = 60
	if got := *s.Settings().HostRules; got != want {
		t.Fatalf("settings aliased caller: %+v", got)
	}
	if _, err := s.Save(NotifyConfig{Enabled: true, CooldownMinutes: 4}); err != nil {
		t.Fatal(err)
	}
	reloaded := &Service{path: s.path}
	if err := reloaded.load(); err != nil {
		t.Fatal(err)
	}
	if got := reloaded.Settings(); *got.HostRules != want || got.CooldownMinutes != 4 {
		t.Fatalf("legacy save lost host rules: %+v", got.HostRules)
	}
}

func TestHostRuleValidationRejectsInvalidFieldsAndAcceptsBoundaries(t *testing.T) {
	s := &Service{path: filepath.Join(t.TempDir(), "notify.json"), config: defaultNotifyConfig()}
	for _, tc := range []struct {
		field  string
		change func(*HostAlertRules)
	}{
		{"CPU", func(r *HostAlertRules) { r.CPUThreshold = math.NaN() }},
		{"CPU", func(r *HostAlertRules) { r.CPUThreshold = 0.99 }},
		{"内存", func(r *HostAlertRules) { r.MemoryThreshold = math.Inf(1) }},
		{"内存", func(r *HostAlertRules) { r.MemoryThreshold = 100.01 }},
		{"磁盘", func(r *HostAlertRules) { r.DiskThreshold = math.Inf(-1) }},
		{"磁盘", func(r *HostAlertRules) { r.DiskThreshold = 0 }},
		{"持续时间", func(r *HostAlertRules) { r.SustainMinutes = 0 }},
		{"持续时间", func(r *HostAlertRules) { r.SustainMinutes = 61 }},
	} {
		cfg := s.Settings()
		tc.change(cfg.HostRules)
		if _, err := s.Save(cfg); err == nil || !strings.Contains(err.Error(), tc.field) {
			t.Fatalf("invalid %+v: %v", cfg.HostRules, err)
		}
	}
	if got := *s.Settings().HostRules; got != *defaultHostAlertRules() {
		t.Fatalf("rejected rules persisted: %+v", got)
	}
	for _, minutes := range []int{1, 60} {
		cfg := s.Settings()
		cfg.HostRules.CPUThreshold, cfg.HostRules.MemoryThreshold, cfg.HostRules.SustainMinutes = 1, 100, minutes
		if _, err := s.Save(cfg); err != nil {
			t.Fatal(err)
		}
	}
}

func newHostMonitor(t *testing.T) *Service {
	t.Helper()
	s, _ := newTestNotifyService(t, "http://showdoc.example.test")
	s.client = &http.Client{Transport: queueRoundTripper(func(*http.Request) (*http.Response, error) {
		return queueResponse(http.StatusOK, `{"error_code":0}`), nil
	})}
	cfg := s.Settings()
	cfg.AllContainers = false
	cfg.HostRules.CPUEnabled, cfg.HostRules.MemoryEnabled, cfg.HostRules.DiskEnabled = true, true, true
	cfg.HostRules.NodeOffline = true
	if _, err := s.Save(cfg); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close(context.Background()) })
	return s
}

func checkHostHistory(t *testing.T, s *Service, want ...string) []*sqlite.NotifyAlertRecord {
	t.Helper()
	history, err := s.History(100)
	if err != nil {
		t.Fatal(err)
	}
	slices.Reverse(history)
	var got []string
	for _, rec := range history {
		if rec.Status != "sent" || rec.ContainerName != rec.NodeName || rec.ContainerID != "" || rec.NodeName == "" {
			t.Fatalf("unexpected host history: %+v", rec)
		}
		got = append(got, rec.EventType)
	}
	if !slices.Equal(got, want) {
		t.Fatalf("events=%v, want %v", got, want)
	}
	return history
}

func TestHostSpikeResetsSustainAndRecoveryRequiresHysteresis(t *testing.T) {
	s := newHostMonitor(t)
	base := time.Unix(1700000000, 0)
	sample := func(seconds int, cpu float64) {
		s.HandleHostMetrics(t.Context(), HostMetricSnapshot{NodeID: "n", NodeName: "主机一", CPU: cpu, Timestamp: base.Add(time.Duration(seconds) * time.Second)})
	}
	sample(0, 95)
	sample(119, 89)
	sample(120, 90)
	sample(239, 96)
	checkHostHistory(t, s)
	sample(240, 96)
	sample(241, 98)
	sample(242, 88)
	sample(243, 85)
	for i, invalid := range []float64{math.NaN(), math.Inf(1), math.Inf(-1), -1} {
		sample(244+i, invalid)
	}
	high := checkHostHistory(t, s, AlertEventHostCPU)[0]
	for _, detail := range []string{"主机一", "96.00%", "90.00%", "2 分钟"} {
		if !strings.Contains(high.Content, detail) {
			t.Fatalf("missing %s: %s", detail, high.Content)
		}
	}
	sample(248, 84)
	sample(249, 84)
	checkHostHistory(t, s, AlertEventHostCPU, AlertEventHostRecovery)
	sample(250, 99)
	sample(370, 99)
	checkHostHistory(t, s, AlertEventHostCPU, AlertEventHostRecovery)
	sample(840, 99)
	checkHostHistory(t, s, AlertEventHostCPU, AlertEventHostRecovery, AlertEventHostCPU)
}

func TestHostMetricsSeparateNodesAndRecoveryCooldowns(t *testing.T) {
	s := newHostMonitor(t)
	a := HostMetricSnapshot{NodeID: "a", Memory: 90, Disk: 85, Timestamp: time.Unix(1700000000, 0)}
	s.HandleHostMetrics(t.Context(), a)
	a.Timestamp = a.Timestamp.Add(2 * time.Minute)
	b := a
	b.NodeID = "b"
	s.HandleHostMetrics(t.Context(), b)
	s.HandleHostMetrics(t.Context(), a)
	a.Memory, a.Disk = 80, 79
	a.Timestamp = a.Timestamp.Add(time.Second)
	s.HandleHostMetrics(t.Context(), a)
	b.Timestamp = b.Timestamp.Add(2 * time.Minute)
	s.HandleHostMetrics(t.Context(), b)
	hist := checkHostHistory(t, s, AlertEventHostMemory, AlertEventHostDisk, AlertEventHostRecovery, AlertEventHostRecovery, AlertEventHostMemory, AlertEventHostDisk)
	if hist[0].NodeID != "a" || hist[4].NodeID != "b" {
		t.Fatalf("wrong node: %+v", hist)
	}
}

func TestWorkerOfflineOnceRecoversAndForgettingClearsOnlyThatWorker(t *testing.T) {
	s := newHostMonitor(t)
	now := time.Unix(1700000000, 0)
	s.nowFunc = func() time.Time { return now }
	status := func(id string, online bool) {
		s.HandleNodeStatus(t.Context(), id, "工作节点", online, now.Add(-time.Minute))
	}
	status("", false)
	status("master", false)
	status("w", true)
	status("w", false)
	now = now.Add(11 * time.Minute)
	status("w", false)
	status("w", true)
	status("w", true)
	checkHostHistory(t, s, AlertEventNodeOffline, AlertEventNodeOnline)
	status("w", false)
	status("w2", false)
	for _, id := range []string{"w", "w2"} {
		for _, at := range []time.Time{now.Add(-2 * time.Minute), now} {
			s.HandleHostMetrics(t.Context(), HostMetricSnapshot{NodeID: id, CPU: 95, Timestamp: at})
		}
	}
	s.ForgetNode("w")
	if _, ok := s.nodeKnown["w"]; ok || s.nodeOfflineAlerted["w"] || len(s.hostBreachSince) != 1 || len(s.hostActiveAbnormal) != 1 || len(s.cooldowns) != 2 {
		t.Fatalf("stale state: %+v %+v %+v", s.nodeKnown, s.hostBreachSince, s.cooldowns)
	}
	status("w", true)
	status("w2", false)
	status("w", false)
	checkHostHistory(t, s, AlertEventNodeOffline, AlertEventNodeOnline, AlertEventNodeOffline, AlertEventNodeOffline, AlertEventHostCPU, AlertEventHostCPU, AlertEventNodeOffline)
}

func TestWorkerStillOfflineAfterCooldownAlertsAgain(t *testing.T) {
	s := newHostMonitor(t)
	base := time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC)
	now := base
	s.nowFunc = func() time.Time { return now }
	status := func(minute int, online bool) {
		now = base.Add(time.Duration(minute) * time.Minute)
		s.HandleNodeStatus(t.Context(), "w", "worker", online, time.Time{})
	}
	status(0, false)
	status(2, true)
	status(4, false)
	checkHostHistory(t, s, AlertEventNodeOffline, AlertEventNodeOnline)
	status(11, false)
	checkHostHistory(t, s, AlertEventNodeOffline, AlertEventNodeOnline, AlertEventNodeOffline)
	status(11, true) // The previous recovery is still cooling down.
	status(12, true)
	checkHostHistory(t, s, AlertEventNodeOffline, AlertEventNodeOnline, AlertEventNodeOffline, AlertEventNodeOnline)
}

func TestWorkerFullQueueRetriesOfflineOnceAcrossConcurrentObservations(t *testing.T) {
	s := newHostMonitor(t)
	// A prefilled queue without a consumer makes rejection deterministic.
	s.eventQueue = make(chan ContainerAlertEvent, 1)
	s.eventQueue <- ContainerAlertEvent{}
	offline := func() { s.HandleNodeStatusAsync("w", "worker", false, time.Time{}) }
	offline()
	if online, known := s.nodeKnown["w"]; !known || online || s.nodeOfflineAlerted["w"] || len(s.cooldowns) != 0 {
		t.Fatalf("rejected offline: known=%v alerted=%v cooldowns=%v", s.nodeKnown, s.nodeOfflineAlerted, s.cooldowns)
	}
	<-s.eventQueue
	s.eventQueue = nil // Let EnqueueEvent start the real consumer for the retries.
	var wg sync.WaitGroup
	for range 8 {
		wg.Go(offline)
	}
	wg.Wait()
	s.Close(context.Background())
	checkHostHistory(t, s, AlertEventNodeOffline)
}

func TestWorkerPendingOfflineDeduplicatesUntilDeliveryAdmission(t *testing.T) {
	s := newHostMonitor(t)
	s.eventQueue = make(chan ContainerAlertEvent, 8)
	var wg sync.WaitGroup
	for range cap(s.eventQueue) {
		wg.Go(func() { s.HandleNodeStatusAsync("w", "worker", false, time.Time{}) })
	}
	wg.Wait()
	if len(s.eventQueue) != 1 || s.nodeOfflineAlerted["w"] || len(s.cooldowns) != 0 {
		t.Fatalf("pending offline: queued=%d alerted=%v cooldowns=%v", len(s.eventQueue), s.nodeOfflineAlerted, s.cooldowns)
	}
}

func nextHostEvent(t *testing.T, s *Service) ContainerAlertEvent {
	t.Helper()
	select {
	case ev := <-s.eventQueue:
		return ev
	default:
		t.Fatal("missing queued host event")
		return ContainerAlertEvent{}
	}
}

func deliverHostJob(t *testing.T, s *Service, channel string, queue <-chan alertDelivery) {
	t.Helper()
	select {
	case job := <-queue:
		if err := s.deliverAlert(t.Context(), channel, job.event, job.alert, job.send); err != nil {
			t.Fatal(err)
		}
	default:
		t.Fatalf("missing %s delivery", channel)
	}
}

func TestWorkerFullDeliveryQueuesRetryOfflineAndOnlineAfterDrain(t *testing.T) {
	s := newHostMonitor(t)
	cfg := s.Settings()
	cfg.Webhook = &WebhookConfig{Enabled: true, URL: "https://webhook.example.test"}
	if _, err := s.Save(cfg); err != nil {
		t.Fatal(err)
	}
	s.webhookClient = &http.Client{Transport: queueRoundTripper(func(*http.Request) (*http.Response, error) {
		return queueResponse(http.StatusNoContent, ""), nil
	})}
	s.eventQueue = make(chan ContainerAlertEvent, 2)
	showdoc, webhook := make(chan alertDelivery, 1), make(chan alertDelivery, 1)
	showdoc <- alertDelivery{}
	for _, kind := range []string{AlertEventNodeOffline, AlertEventNodeOnline} {
		online := kind == AlertEventNodeOnline
		observe := func() {
			s.HandleNodeStatusAsync("w", "worker", online, time.Time{})
			s.dispatchQueuedEvent(nextHostEvent(t, s), showdoc, webhook)
		}
		webhook <- alertDelivery{}
		observe()
		if _, ok := s.cooldowns["w|"+kind]; ok || s.nodeOfflineAlerted["w"] != online {
			t.Fatalf("dropped %s changed state: alerted=%v cooldowns=%v", kind, s.nodeOfflineAlerted, s.cooldowns)
		}
		<-webhook // Showdoc stays full: Webhook admission alone must commit.
		observe()
		if s.cooldowns["w|"+kind].IsZero() || s.nodeOfflineAlerted["w"] == online {
			t.Fatalf("accepted %s not committed: alerted=%v cooldowns=%v", kind, s.nodeOfflineAlerted, s.cooldowns)
		}
		deliverHostJob(t, s, webhookChannel, webhook)
	}
	checkHostHistory(t, s, AlertEventNodeOffline, AlertEventNodeOnline)
}

func TestHostFullDeliveryQueueRetriesOnlyDroppedMetricsAndRecoveries(t *testing.T) {
	s := newHostMonitor(t)
	s.eventQueue = make(chan ContainerAlertEvent, 2)
	showdoc := make(chan alertDelivery, 1)
	snap := HostMetricSnapshot{NodeID: "w", CPU: 95, Disk: 95, Timestamp: time.Unix(1700000000, 0)}
	s.HandleHostMetricsAsync(snap)
	snap.Timestamp = snap.Timestamp.Add(2 * time.Minute)
	for _, recovery := range []bool{false, true} {
		cpuKind, diskKind := AlertEventHostCPU, AlertEventHostDisk
		if recovery {
			snap.CPU, snap.Disk = 10, 10
			cpuKind, diskKind = AlertEventHostRecovery, AlertEventHostRecovery
		}
		observe := func() {
			s.HandleHostMetricsAsync(snap)
			s.dispatchQueuedEvent(nextHostEvent(t, s), showdoc, nil)
		}
		observe() // CPU fills the only slot, leaving no room for disk.
		if s.hostActiveAbnormal["w|host_cpu"] == recovery || s.hostActiveAbnormal["w|host_disk"] != recovery ||
			!s.cooldowns["w|host_cpu|"+cpuKind].Equal(snap.Timestamp) || !s.cooldowns["w|host_disk|"+diskKind].IsZero() {
			t.Fatalf("partial admission: active=%v cooldowns=%v", s.hostActiveAbnormal, s.cooldowns)
		}
		deliverHostJob(t, s, showdocChannel, showdoc)
		snap.Timestamp = snap.Timestamp.Add(time.Second)
		observe()
		if s.hostActiveAbnormal["w|host_disk"] == recovery || !s.cooldowns["w|host_disk|"+diskKind].Equal(snap.Timestamp) {
			t.Fatalf("disk retry: active=%v cooldowns=%v", s.hostActiveAbnormal, s.cooldowns)
		}
		deliverHostJob(t, s, showdocChannel, showdoc)
		snap.Timestamp = snap.Timestamp.Add(time.Second)
	}
	history := checkHostHistory(t, s, AlertEventHostCPU, AlertEventHostDisk, AlertEventHostRecovery, AlertEventHostRecovery)
	if !strings.Contains(history[2].Title, "CPU") || !strings.Contains(history[3].Title, "磁盘") {
		t.Fatalf("unexpected recovery order: %s, %s", history[2].Title, history[3].Title)
	}
}

func TestForgottenWorkerCannotCommitStaleOfflineAfterReregistration(t *testing.T) {
	s := newHostMonitor(t)
	s.eventQueue = make(chan ContainerAlertEvent, 2)
	showdoc := make(chan alertDelivery, 1)
	s.HandleNodeStatusAsync("w", "old", false, time.Time{})
	s.ForgetNode("w")
	s.HandleNodeStatusAsync("w", "new", false, time.Time{})
	s.dispatchQueuedEvent(nextHostEvent(t, s), showdoc, nil)
	if len(showdoc) != 0 || s.nodeOfflineAlerted["w"] || len(s.cooldowns) != 0 {
		t.Fatal("forgotten alert was admitted")
	}
	s.dispatchQueuedEvent(nextHostEvent(t, s), showdoc, nil)
	deliverHostJob(t, s, showdocChannel, showdoc)
	if rec := checkHostHistory(t, s, AlertEventNodeOffline)[0]; rec.NodeName != "new" {
		t.Fatalf("wrong worker: %+v", rec)
	}
}

func TestSilentRecoveryBeforeAdmissionDoesNotLeaveWorkerOffline(t *testing.T) {
	s := newHostMonitor(t)
	cfg := s.Settings()
	cfg.Recovery = false
	if _, err := s.Save(cfg); err != nil {
		t.Fatal(err)
	}
	s.eventQueue = make(chan ContainerAlertEvent, 2)
	showdoc := make(chan alertDelivery, 1)
	s.HandleNodeStatusAsync("w", "worker", false, time.Time{})
	s.HandleNodeStatusAsync("w", "worker", true, time.Time{})
	s.dispatchQueuedEvent(nextHostEvent(t, s), showdoc, nil)
	if len(showdoc) != 1 || len(s.eventQueue) != 0 || s.nodeOfflineAlerted["w"] || s.cooldowns["w|node_offline"].IsZero() {
		t.Fatalf("silent recovery: queued=%d alerted=%v cooldowns=%v", len(s.eventQueue), s.nodeOfflineAlerted, s.cooldowns)
	}
}

func TestDroppedOfflineDoesNotDeliverQueuedRecovery(t *testing.T) {
	s := newHostMonitor(t)
	s.eventQueue = make(chan ContainerAlertEvent, 2)
	showdoc := make(chan alertDelivery, 1)
	showdoc <- alertDelivery{}
	s.HandleNodeStatusAsync("w", "worker", false, time.Time{})
	s.HandleNodeStatusAsync("w", "worker", true, time.Time{})
	s.dispatchQueuedEvent(nextHostEvent(t, s), showdoc, nil)
	<-showdoc
	s.dispatchQueuedEvent(nextHostEvent(t, s), showdoc, nil)
	if len(showdoc) != 0 || len(s.cooldowns) != 0 || len(s.deliveryPolicy.pendingHostAlerts) != 0 {
		t.Fatalf("unmatched recovery: jobs=%d cooldowns=%v pending=%v", len(showdoc), s.cooldowns, s.deliveryPolicy.pendingHostAlerts)
	}
}

func TestHostFullQueueRetriesBreachAndRecoveryBatches(t *testing.T) {
	s := newHostMonitor(t)
	s.eventQueue = make(chan ContainerAlertEvent, 1)
	snap := HostMetricSnapshot{NodeID: "w", CPU: 95, Disk: 95, Timestamp: time.Unix(1700000000, 0)}
	s.HandleHostMetricsAsync(snap)
	snap.Timestamp = snap.Timestamp.Add(2 * time.Minute)
	for _, want := range [][]string{{AlertEventHostCPU, AlertEventHostDisk}, {AlertEventHostRecovery, AlertEventHostRecovery}} {
		s.eventQueue <- ContainerAlertEvent{}
		s.HandleHostMetricsAsync(snap)
		<-s.eventQueue
		s.HandleHostMetricsAsync(snap)
		select {
		case ev := <-s.eventQueue:
			var got []string
			for _, alert := range ev.hostAlerts {
				got = append(got, alert.eventType)
			}
			if !slices.Equal(got, want) {
				t.Fatalf("retry events=%v, want %v", got, want)
			}
			s.dispatchQueuedEvent(ev, make(chan alertDelivery, len(want)), nil)
		default:
			t.Fatalf("retry did not enqueue %v", want)
		}
		snap.CPU, snap.Disk = 10, 10
		snap.Timestamp = snap.Timestamp.Add(time.Minute)
	}
}

func TestHostSuppressedBreachDoesNotTriggerUnmatchedRecovery(t *testing.T) {
	s := newHostMonitor(t)
	sample := func(minute int, cpu float64) {
		s.HandleHostMetrics(t.Context(), HostMetricSnapshot{NodeID: "w", CPU: cpu, Timestamp: time.Unix(1700000000, 0).Add(time.Duration(minute) * time.Minute)})
	}
	sample(0, 95)
	sample(2, 95)
	sample(3, 10)
	sample(4, 95)
	sample(6, 95)
	sample(14, 10)
	checkHostHistory(t, s, AlertEventHostCPU, AlertEventHostRecovery)
}

func TestHostDisabledRulesAndRecoveryDoNotNotify(t *testing.T) {
	s := newHostMonitor(t)
	cfg := s.Settings()
	cfg.Recovery = false
	cfg.HostRules.MemoryEnabled = false
	cfg.HostRules.NodeOffline = false
	if _, err := s.Save(cfg); err != nil {
		t.Fatal(err)
	}
	snap := HostMetricSnapshot{NodeID: "w", CPU: 95, Memory: 99, Timestamp: time.Unix(1700000000, 0)}
	s.HandleHostMetrics(t.Context(), snap)
	snap.Timestamp = snap.Timestamp.Add(time.Minute)
	s.HandleNodeStatus(t.Context(), "w", "", false, snap.Timestamp)
	s.HandleNodeStatus(t.Context(), "w", "", true, snap.Timestamp)
	snap.Timestamp = snap.Timestamp.Add(2 * time.Minute)
	s.HandleHostMetrics(t.Context(), snap)
	checkHostHistory(t, s)
	snap.Timestamp = snap.Timestamp.Add(2 * time.Minute)
	s.HandleHostMetrics(t.Context(), snap)
	snap.CPU = 5
	s.HandleHostMetrics(t.Context(), snap)
	checkHostHistory(t, s, AlertEventHostCPU)
}

func TestHostAsyncDrainsBothChannelsWithoutBlockingSamples(t *testing.T) {
	s := newHostMonitor(t)
	cfg := s.Settings()
	cfg.Webhook = &WebhookConfig{Enabled: true, URL: "https://webhook.example.test"}
	if _, err := s.Save(cfg); err != nil {
		t.Fatal(err)
	}
	started, release := make(chan struct{}), make(chan struct{})
	unblock := sync.OnceFunc(func() { close(release) })
	defer unblock()
	signal := sync.OnceFunc(func() { close(started) })
	s.client = &http.Client{Transport: queueRoundTripper(func(req *http.Request) (*http.Response, error) {
		signal()
		select {
		case <-release:
			return queueResponse(200, `{"error_code":0}`), nil
		case <-req.Context().Done():
			return nil, req.Context().Err()
		}
	})}
	webhook := make(chan string, 3)
	s.webhookClient = &http.Client{Transport: queueRoundTripper(func(req *http.Request) (*http.Response, error) {
		var payload struct{ Event string }
		if err := json.NewDecoder(req.Body).Decode(&payload); err != nil {
			return nil, err
		}
		webhook <- payload.Event
		return queueResponse(204, ""), nil
	})}
	submitted := make(chan struct{})
	go func() {
		defer close(submitted)
		now := time.Now()
		s.HandleNodeStatusAsync("w", "worker", false, now)
		s.HandleNodeStatusAsync("w", "worker", true, now)
		s.HandleHostMetricsAsync(HostMetricSnapshot{NodeID: "w", NodeName: "worker", CPU: 95, Timestamp: now})
		s.HandleHostMetricsAsync(HostMetricSnapshot{NodeID: "w", NodeName: "worker", CPU: 95, Timestamp: now.Add(2 * time.Minute)})
	}()
	for _, ch := range []chan struct{}{started, submitted} {
		select {
		case <-ch:
		case <-time.After(2 * time.Second):
			t.Fatal("blocked on Showdoc")
		}
	}
	for _, want := range []string{AlertEventNodeOffline, AlertEventNodeOnline, AlertEventHostCPU} {
		select {
		case got := <-webhook:
			if got != want {
				t.Fatalf("Webhook=%s, want %s", got, want)
			}
		case <-time.After(2 * time.Second):
			t.Fatal("Webhook blocked by Showdoc")
		}
	}
	unblock()
	s.Close(context.Background())
	s.HandleNodeStatusAsync("after-close", "", false, time.Now())
	hist, err := s.History(10)
	if err != nil || len(hist) != 6 {
		t.Fatalf("history length=%d: %v", len(hist), err)
	}
	for _, rec := range hist {
		if rec.Status != "sent" || rec.NodeID != "w" || rec.ContainerName != "worker" || rec.ContainerID != "" {
			t.Fatalf("bad history: %+v", rec)
		}
	}
}

func TestHostConcurrentSubmissionsAndCloseJoinCanceledDelivery(t *testing.T) {
	s := newHostMonitor(t)
	started, stopped := make(chan struct{}), make(chan struct{})
	s.client = &http.Client{Transport: queueRoundTripper(func(req *http.Request) (*http.Response, error) {
		close(started)
		<-req.Context().Done()
		close(stopped)
		return nil, req.Context().Err()
	})}
	s.HandleNodeStatusAsync("w", "", false, time.Now())
	select {
	case <-started:
	case <-time.After(2 * time.Second):
		t.Fatal("delivery not started")
	}
	var wg sync.WaitGroup
	for range 8 {
		wg.Go(func() {
			s.HandleNodeStatusAsync("w", "", true, time.Now())
			s.HandleHostMetricsAsync(HostMetricSnapshot{NodeID: "w", Disk: 90, Timestamp: time.Now()})
			s.ForgetNode("w")
		})
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	s.Close(ctx)
	wg.Wait()
	select {
	case <-stopped:
	default:
		t.Fatal("Close returned before delivery stopped")
	}
}

func TestHostSampleHookFeedsAlertsWithoutHistoryStorage(t *testing.T) {
	s := newHostMonitor(t)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	now := time.Unix(1700000000, 0)
	samples := 0
	collector := system.NewMetricsService(nil,
		system.WithMetricsInterval(10*time.Millisecond),
		system.WithMetricsSampler(func() system.MetricSample { return system.MetricSample{CPU: 97} }),
		system.WithMetricsOnSample(func(sample system.MetricSample) {
			s.HandleHostMetricsAsync(HostMetricSnapshot{NodeID: "local", NodeName: "master", CPU: sample.CPU, Timestamp: now})
			now = now.Add(2 * time.Minute)
			samples++
			if samples == 2 {
				cancel()
			}
		}),
	)
	collector.Start(ctx)
	select {
	case <-ctx.Done():
	case <-time.After(2 * time.Second):
		cancel()
		collector.Close(context.Background())
		t.Fatal("collector did not publish both readings")
	}
	collector.Close(context.Background())
	s.Close(context.Background())
	checkHostHistory(t, s, AlertEventHostCPU)
}
