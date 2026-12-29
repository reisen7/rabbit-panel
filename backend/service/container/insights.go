package container

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/docker/docker/api/types"
	"github.com/docker/docker/api/types/filters"
	"github.com/docker/docker/api/types/volume"

	model "rabbit-panel/model/container"
)

const (
	topStatsCacheTTL          = 5 * time.Second
	insightsWorkerPool        = 4
	maxInsightsScanContainers = 200
)

var sensitivePublicPorts = map[int]string{
	3306:  "MySQL",
	5432:  "PostgreSQL",
	6379:  "Redis",
	27017: "MongoDB",
	9200:  "Elasticsearch",
	9300:  "Elasticsearch",
	11211: "Memcached",
	2379:  "etcd",
	5984:  "CouchDB",
}

type topStatsCache struct {
	mu           sync.Mutex
	sampledAt    time.Time
	totalRunning int
	items        []model.TopContainerStat
}

// GetTopContainers samples CPU/memory stats for running containers with bounded
// concurrency and a short TTL cache so dashboard polling does not hammer Docker.
func (s *Service) GetTopContainers(ctx context.Context, refresh bool) (*model.TopContainersResponse, error) {
	if !refresh {
		s.topCache.mu.Lock()
		if !s.topCache.sampledAt.IsZero() && time.Since(s.topCache.sampledAt) < topStatsCacheTTL {
			cloned := make([]model.TopContainerStat, len(s.topCache.items))
			copy(cloned, s.topCache.items)
			resp := &model.TopContainersResponse{
				Items:        cloned,
				TotalRunning: s.topCache.totalRunning,
				SampledAt:    s.topCache.sampledAt.UTC().Format(time.RFC3339),
			}
			s.topCache.mu.Unlock()
			return resp, nil
		}
		s.topCache.mu.Unlock()
	}

	sampleCtx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()

	f := filters.NewArgs()
	f.Add("status", "running")
	running, err := s.dockerRepo.ContainerList(sampleCtx, types.ContainerListOptions{Filters: f})
	if err != nil {
		return nil, err
	}

	toScan := running
	if len(toScan) > maxInsightsScanContainers {
		toScan = toScan[:maxInsightsScanContainers]
	}

	items := make([]model.TopContainerStat, 0, len(toScan))
	var mu sync.Mutex
	jobs := make(chan types.Container)
	workers := insightsWorkerPool
	if len(toScan) < workers {
		workers = len(toScan)
	}
	var wg sync.WaitGroup
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for c := range jobs {
				if sampleCtx.Err() != nil {
					return
				}
				stat, ok := s.sampleOneContainerStat(sampleCtx, c)
				if !ok {
					continue
				}
				mu.Lock()
				items = append(items, stat)
				mu.Unlock()
			}
		}()
	}
feedTop:
	for _, c := range toScan {
		select {
		case jobs <- c:
		case <-sampleCtx.Done():
			break feedTop
		}
	}
	close(jobs)
	wg.Wait()

	sort.Slice(items, func(i, j int) bool {
		if items[i].CPUPercent != items[j].CPUPercent {
			return items[i].CPUPercent > items[j].CPUPercent
		}
		if items[i].MemoryUsage != items[j].MemoryUsage {
			return items[i].MemoryUsage > items[j].MemoryUsage
		}
		return items[i].Name < items[j].Name
	})

	now := time.Now().UTC()
	s.topCache.mu.Lock()
	s.topCache.sampledAt = now
	s.topCache.totalRunning = len(running)
	s.topCache.items = make([]model.TopContainerStat, len(items))
	copy(s.topCache.items, items)
	s.topCache.mu.Unlock()

	return &model.TopContainersResponse{
		Items:        items,
		TotalRunning: len(running),
		SampledAt:    now.Format(time.RFC3339),
	}, nil
}

func (s *Service) sampleOneContainerStat(ctx context.Context, c types.Container) (model.TopContainerStat, bool) {
	reqCtx, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()

	var configuredLimit int64
	if info, err := s.dockerRepo.ContainerInspect(reqCtx, c.ID); err == nil && info.ContainerJSONBase != nil && info.HostConfig != nil {
		configuredLimit = info.HostConfig.Memory
	}

	resp, err := s.dockerRepo.ContainerStats(reqCtx, c.ID, false)
	if err != nil {
		return model.TopContainerStat{}, false
	}
	defer resp.Body.Close()

	var raw types.StatsJSON
	if err := json.NewDecoder(resp.Body).Decode(&raw); err != nil {
		return model.TopContainerStat{}, false
	}

	cpuPercent := calcCPUPercent(raw.CPUStats, raw.PreCPUStats)

	memLimit := int64(raw.MemoryStats.Limit)
	hasMemLimit := configuredLimit > 0
	if hasMemLimit {
		memLimit = configuredLimit
	}
	memUsage := int64(raw.MemoryStats.Usage)
	if raw.MemoryStats.Stats != nil {
		if cache, ok := raw.MemoryStats.Stats["cache"]; ok {
			memUsage -= int64(cache)
		} else if totalInactive, ok := raw.MemoryStats.Stats["total_inactive_file"]; ok {
			memUsage -= int64(totalInactive)
		} else if inactive, ok := raw.MemoryStats.Stats["inactive_file"]; ok {
			memUsage -= int64(inactive)
		}
	}
	if memUsage < 0 {
		memUsage = int64(raw.MemoryStats.Usage)
	}
	memPercent := 0.0
	if memLimit > 0 {
		memPercent = float64(memUsage) / float64(memLimit) * 100.0
	}

	shortID := c.ID
	if len(shortID) > 12 {
		shortID = shortID[:12]
	}
	name := shortID
	if len(c.Names) > 0 && strings.TrimPrefix(c.Names[0], "/") != "" {
		name = strings.TrimPrefix(c.Names[0], "/")
	}

	return model.TopContainerStat{
		ID:             shortID,
		Name:           name,
		Image:          c.Image,
		CPUPercent:     cpuPercent,
		MemoryUsage:    memUsage,
		MemoryLimit:    memLimit,
		MemoryPercent:  memPercent,
		HasMemoryLimit: hasMemLimit,
	}, true
}

func calcCPUPercent(cpuStats, preCPUStats types.CPUStats) float64 {
	// Guard before uint64 subtraction: Docker counters can regress on restart or
	// cgroup reset, which would otherwise underflow to ~1.84e19.
	if cpuStats.CPUUsage.TotalUsage <= preCPUStats.CPUUsage.TotalUsage ||
		cpuStats.SystemUsage <= preCPUStats.SystemUsage {
		return 0.0
	}
	onlineCPUs := cpuStats.OnlineCPUs
	if onlineCPUs == 0 {
		onlineCPUs = uint32(len(cpuStats.CPUUsage.PercpuUsage))
	}
	if onlineCPUs == 0 {
		onlineCPUs = 1
	}
	cpuDelta := float64(cpuStats.CPUUsage.TotalUsage - preCPUStats.CPUUsage.TotalUsage)
	systemDelta := float64(cpuStats.SystemUsage - preCPUStats.SystemUsage)
	return (cpuDelta / systemDelta) * float64(onlineCPUs) * 100.0
}

// RunHealthAudit evaluates pure deterministic security and resource health rules
// against the node's containers, images, and volumes without calling any LLM.
func (s *Service) RunHealthAudit(ctx context.Context) (*model.HealthAuditResponse, error) {
	auditCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()

	containers, err := s.dockerRepo.ContainerList(auditCtx, types.ContainerListOptions{All: true})
	if err != nil {
		return nil, err
	}

	var (
		mu       sync.Mutex
		findings []model.HealthAuditFinding
	)
	addFinding := func(f model.HealthAuditFinding) {
		mu.Lock()
		findings = append(findings, f)
		mu.Unlock()
	}

	stoppedCount := 0
	for _, c := range containers {
		if c.State == "exited" || c.State == "dead" {
			stoppedCount++
		}
	}

	toScan := containers
	if len(toScan) > maxInsightsScanContainers {
		toScan = toScan[:maxInsightsScanContainers]
	}

	jobs := make(chan types.Container)
	workers := insightsWorkerPool
	if len(toScan) < workers {
		workers = len(toScan)
	}
	var wg sync.WaitGroup
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for c := range jobs {
				if auditCtx.Err() != nil {
					return
				}

				inspectCtx, inspectCancel := context.WithTimeout(auditCtx, 3*time.Second)
				info, err := s.dockerRepo.ContainerInspect(inspectCtx, c.ID)
				inspectCancel()
				if err != nil || info.ContainerJSONBase == nil {
					continue
				}

				shortID := c.ID
				if len(shortID) > 12 {
					shortID = shortID[:12]
				}
				name := strings.TrimPrefix(info.Name, "/")
				if name == "" && len(c.Names) > 0 {
					name = strings.TrimPrefix(c.Names[0], "/")
				}
				if name == "" {
					name = shortID
				}

				isRunning := info.State != nil && info.State.Running

				// Rule 1: Sensitive DB/cache/admin ports bound publicly on 0.0.0.0 / :: / empty hostIP.
				if info.HostConfig != nil && isRunning {
					exposed := findPublicSensitivePorts(info)
					if len(exposed) > 0 {
						addFinding(model.HealthAuditFinding{
							ID:           "public_db_port:" + shortID,
							Rule:         "public_db_port",
							Severity:     "high",
							ResourceType: "container",
							TargetID:     shortID,
							TargetName:   name,
							Detail:       strings.Join(exposed, ", "),
						})
					}
				}

				// Rule 2: Privileged running container.
				if isRunning && info.HostConfig != nil && info.HostConfig.Privileged {
					addFinding(model.HealthAuditFinding{
						ID:           "privileged_container:" + shortID,
						Rule:         "privileged_container",
						Severity:     "high",
						ResourceType: "container",
						TargetID:     shortID,
						TargetName:   name,
						Detail:       "privileged=true",
					})
				}

				// Rule 3: Missing memory limit on running container.
				if isRunning && (info.HostConfig == nil || info.HostConfig.Memory <= 0) {
					addFinding(model.HealthAuditFinding{
						ID:           "no_memory_limit:" + shortID,
						Rule:         "no_memory_limit",
						Severity:     "medium",
						ResourceType: "container",
						TargetID:     shortID,
						TargetName:   name,
						Detail:       "memory=unlimited",
					})
				}

				// Rule 4: Abnormal state (OOMKilled, unhealthy, restart storm, or non-zero exit).
				if info.State != nil {
					reasons := make([]string, 0, 3)
					severity := "medium"
					if info.State.OOMKilled {
						reasons = append(reasons, "OOMKilled")
						severity = "high"
					}
					if info.State.Health != nil && info.State.Health.Status == "unhealthy" {
						reasons = append(reasons, "unhealthy")
						severity = "high"
					}
					if info.RestartCount >= 5 {
						reasons = append(reasons, fmt.Sprintf("restarts=%d", info.RestartCount))
						severity = "high"
					}
					if !info.State.Running && info.State.ExitCode != 0 {
						reasons = append(reasons, fmt.Sprintf("exit=%d", info.State.ExitCode))
					}
					if len(reasons) > 0 {
						addFinding(model.HealthAuditFinding{
							ID:           "abnormal_container:" + shortID,
							Rule:         "abnormal_container",
							Severity:     severity,
							ResourceType: "container",
							TargetID:     shortID,
							TargetName:   name,
							Detail:       strings.Join(reasons, ", "),
						})
					}
				}
			}
		}()
	}
feedAudit:
	for _, c := range toScan {
		select {
		case jobs <- c:
		case <-auditCtx.Done():
			break feedAudit
		}
	}
	close(jobs)
	wg.Wait()

	// Rule 5: Unused dangling images, unused volumes, and stopped containers.
	danglingFilter := filters.NewArgs()
	danglingFilter.Add("dangling", "true")
	if imgs, err := s.dockerRepo.ImageList(auditCtx, types.ImageListOptions{Filters: danglingFilter}); err == nil && len(imgs) > 0 {
		var totalBytes int64
		for _, img := range imgs {
			totalBytes += img.Size
		}
		addFinding(model.HealthAuditFinding{
			ID:           "unused_images",
			Rule:         "unused_images",
			Severity:     "low",
			ResourceType: "image",
			TargetID:     "",
			TargetName:   "images",
			Detail:       fmt.Sprintf("%d", len(imgs)),
			Meta:         strconv.FormatInt(totalBytes, 10),
		})
	}

	unusedVolFilter := filters.NewArgs()
	unusedVolFilter.Add("dangling", "true")
	if vols, err := s.dockerRepo.VolumeList(auditCtx, volume.ListOptions{Filters: unusedVolFilter}); err == nil && len(vols.Volumes) > 0 {
		addFinding(model.HealthAuditFinding{
			ID:           "unused_volumes",
			Rule:         "unused_volumes",
			Severity:     "low",
			ResourceType: "volume",
			TargetID:     "",
			TargetName:   "volumes",
			Detail:       fmt.Sprintf("%d", len(vols.Volumes)),
		})
	}

	if stoppedCount > 0 {
		addFinding(model.HealthAuditFinding{
			ID:           "stopped_containers",
			Rule:         "stopped_containers",
			Severity:     "low",
			ResourceType: "container",
			TargetID:     "",
			TargetName:   "containers",
			Detail:       fmt.Sprintf("%d", stoppedCount),
		})
	}

	severityRank := map[string]int{"high": 0, "medium": 1, "low": 2}
	sort.Slice(findings, func(i, j int) bool {
		ri, rj := severityRank[findings[i].Severity], severityRank[findings[j].Severity]
		if ri != rj {
			return ri < rj
		}
		if findings[i].Rule != findings[j].Rule {
			return findings[i].Rule < findings[j].Rule
		}
		return findings[i].TargetName < findings[j].TargetName
	})

	summary := model.HealthAuditSummary{Total: len(findings)}
	for _, f := range findings {
		switch f.Severity {
		case "high":
			summary.High++
		case "medium":
			summary.Medium++
		default:
			summary.Low++
		}
	}

	score := 100 - summary.High*15 - summary.Medium*6 - summary.Low*3
	if score < 0 {
		score = 0
	}

	if findings == nil {
		findings = []model.HealthAuditFinding{}
	}

	return &model.HealthAuditResponse{
		Score:             score,
		Summary:           summary,
		Findings:          findings,
		ScannedContainers: len(toScan),
		ScannedAt:         time.Now().UTC().Format(time.RFC3339),
	}, nil
}

func findPublicSensitivePorts(info types.ContainerJSON) []string {
	if info.HostConfig == nil {
		return nil
	}
	seen := make(map[string]struct{})
	out := make([]string, 0)
	for containerPort, bindings := range info.HostConfig.PortBindings {
		portNum := containerPort.Int()
		serviceName, sensitive := sensitivePublicPorts[portNum]
		for _, b := range bindings {
			hostIP := strings.TrimSpace(b.HostIP)
			if hostIP != "" && hostIP != "0.0.0.0" && hostIP != "::" {
				continue
			}
			hostPortNum, _ := strconv.Atoi(strings.TrimSpace(b.HostPort))
			matchedName := serviceName
			if !sensitive {
				if nameByHost, ok := sensitivePublicPorts[hostPortNum]; ok {
					matchedName = nameByHost
					sensitive = true
				}
			}
			if !sensitive {
				continue
			}
			bindAddr := hostIP
			if bindAddr == "" {
				bindAddr = "0.0.0.0"
			}
			entry := fmt.Sprintf("%s:%s->%s (%s)", bindAddr, b.HostPort, string(containerPort), matchedName)
			if _, ok := seen[entry]; !ok {
				seen[entry] = struct{}{}
				out = append(out, entry)
			}
		}
	}
	sort.Strings(out)
	return out
}
