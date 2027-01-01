package system

import (
	"context"
	"errors"
	"log"
	"math"
	"sync"
	"time"

	"rabbit-panel/repository/sqlite"
	"rabbit-panel/tool"
)

const (
	defaultMetricsInterval = 30 * time.Second
	metricsRetention       = 24 * time.Hour
	metricsPruneWindow     = metricsRetention + time.Hour
	maxMetricsPoints       = 180
	metricsTimeLayout      = "2006-01-02 15:04:05"
)

// ErrInvalidMetricsRange is returned when a history range key is not supported.
var ErrInvalidMetricsRange = errors.New("invalid metrics range")

// MetricPoint is one aggregated host resource point returned to the panel UI.
type MetricPoint struct {
	Timestamp   int64   `json:"timestamp"`
	Time        string  `json:"time"`
	CPU         float64 `json:"cpu"`
	Memory      float64 `json:"memory"`
	Disk        float64 `json:"disk"`
	MemoryUsed  uint64  `json:"memoryUsed"`
	MemoryTotal uint64  `json:"memoryTotal"`
	DiskUsed    uint64  `json:"diskUsed"`
	DiskTotal   uint64  `json:"diskTotal"`
}

// MetricsHistoryResponse is the payload of the system stats history endpoint.
type MetricsHistoryResponse struct {
	Range           string        `json:"range"`
	IntervalSeconds int           `json:"intervalSeconds"`
	Points          []MetricPoint `json:"points"`
}

// MetricSample is one raw host resource reading cost before persistence.
type MetricSample struct {
	CPU         float64
	Memory      float64
	MemoryUsed  uint64
	MemoryTotal uint64
	Disk        float64
	DiskUsed    uint64
	DiskTotal   uint64
}

type metricsRangeSpec struct {
	key                 string
	windowSeconds       int64
	bucketSeconds       int
	baseIntervalSeconds int
}

func metricsRangeSpecFor(rangeKey string) (metricsRangeSpec, error) {
	switch rangeKey {
	case "", "1h":
		return metricsRangeSpec{key: "1h", windowSeconds: 3600, baseIntervalSeconds: 30}, nil
	case "6h":
		return metricsRangeSpec{key: "6h", windowSeconds: 21600, bucketSeconds: 180, baseIntervalSeconds: 30}, nil
	case "24h":
		return metricsRangeSpec{key: "24h", windowSeconds: 86400, bucketSeconds: 600, baseIntervalSeconds: 30}, nil
	default:
		return metricsRangeSpec{}, ErrInvalidMetricsRange
	}
}

// EmptyMetricsHistory builds an empty payload for a valid range without needing a repository.
func EmptyMetricsHistory(rangeKey string) (MetricsHistoryResponse, error) {
	spec, err := metricsRangeSpecFor(rangeKey)
	if err != nil {
		return MetricsHistoryResponse{}, err
	}
	return MetricsHistoryResponse{
		Range:           spec.key,
		IntervalSeconds: spec.baseIntervalSeconds,
		Points:          []MetricPoint{},
	}, nil
}

// MetricsOption customizes a MetricsService, primarily for tests.
type MetricsOption func(*MetricsService)

// WithMetricsInterval overrides the periodic sampling interval.
func WithMetricsInterval(interval time.Duration) MetricsOption {
	return func(s *MetricsService) {
		if interval > 0 {
			s.interval = interval
		}
	}
}

// WithMetricsSampler overrides the host metrics sampler.
func WithMetricsSampler(sampler func() MetricSample) MetricsOption {
	return func(s *MetricsService) {
		if sampler != nil {
			s.sampler = sampler
		}
	}
}

// WithMetricsOnSample observes each reading independently of history persistence.
func WithMetricsOnSample(fn func(MetricSample)) MetricsOption {
	return func(s *MetricsService) { s.onSample = fn }
}

// WithMetricsNow overrides the clock used for sampling and history windows.
func WithMetricsNow(now func() time.Time) MetricsOption {
	return func(s *MetricsService) {
		if now != nil {
			s.now = now
		}
	}
}

// MetricsService collects host resource samples and serves downsampled history.
type MetricsService struct {
	repo     sqlite.ISystemMetricsRepository
	now      func() time.Time
	prune    time.Duration
	interval time.Duration
	sampler  func() MetricSample
	onSample func(MetricSample)

	mu      sync.Mutex
	started bool
	wg      sync.WaitGroup
}

// NewMetricsService creates a host metrics collector backed by repo.
func NewMetricsService(repo sqlite.ISystemMetricsRepository, opts ...MetricsOption) *MetricsService {
	s := &MetricsService{
		repo:     repo,
		interval: defaultMetricsInterval,
		prune:    metricsPruneWindow,
		sampler:  defaultMetricsSampler,
		now:      time.Now,
	}
	for _, opt := range opts {
		if opt != nil {
			opt(s)
		}
	}
	if s.interval <= 0 {
		s.interval = defaultMetricsInterval
	}
	if s.prune <= 0 {
		s.prune = metricsPruneWindow
	}
	if s.sampler == nil {
		s.sampler = defaultMetricsSampler
	}
	if s.now == nil {
		s.now = time.Now
	}
	return s
}

func defaultMetricsSampler() MetricSample {
	// A failed read is not a zero-percent recovery. The history table keeps
	// its previous zero fallback, but observers need to distinguish the two.
	sample := MetricSample{CPU: -1, Memory: -1, Disk: -1}
	if cpu, err := tool.GetCPUUsage(); err == nil {
		sample.CPU = cpu
	}
	if mem, err := tool.GetMemoryUsage(); err == nil {
		sample.Memory = mem.Usage
		sample.MemoryUsed = mem.Used
		sample.MemoryTotal = mem.Total
	}
	if disk, err := tool.GetDiskUsage(); err == nil {
		sample.Disk = disk.Usage
		sample.DiskUsed = disk.Used
		sample.DiskTotal = disk.Total
	}
	return sample
}

// Start launches the background collector once; subsequent calls are no-ops.
func (s *MetricsService) Start(ctx context.Context) {
	if s == nil {
		return
	}
	s.mu.Lock()
	if s.started {
		s.mu.Unlock()
		return
	}
	s.started = true
	s.wg.Add(1)
	s.mu.Unlock()
	go s.run(ctx)
}

func (s *MetricsService) run(ctx context.Context) {
	defer s.wg.Done()
	s.collect()
	ticker := time.NewTicker(s.interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			s.collect()
		}
	}
}

func (s *MetricsService) collect() {
	if s.repo == nil && s.onSample == nil {
		return
	}
	sample := s.sampler()
	if s.onSample != nil {
		s.onSample(sample)
	}
	if s.repo == nil {
		return
	}
	now := s.now()
	record := sqlite.SystemMetricRecord{
		SampledAt:   now.Unix(),
		CPU:         max(0, sample.CPU),
		Memory:      max(0, sample.Memory),
		MemoryUsed:  sample.MemoryUsed,
		MemoryTotal: sample.MemoryTotal,
		Disk:        max(0, sample.Disk),
		DiskUsed:    sample.DiskUsed,
		DiskTotal:   sample.DiskTotal,
	}
	if err := s.repo.InsertSystemMetric(record); err != nil {
		log.Printf("记录系统指标失败: %v", err)
	}
	if _, err := s.repo.PruneSystemMetricsBefore(now.Add(-s.prune).Unix()); err != nil {
		log.Printf("清理系统指标失败: %v", err)
	}
}

// Close waits for the background collector to exit or for ctx to expire.
func (s *MetricsService) Close(ctx context.Context) {
	if s == nil {
		return
	}
	if ctx == nil {
		ctx = context.Background()
	}
	done := make(chan struct{})
	go func() {
		s.wg.Wait()
		close(done)
	}()
	select {
	case <-done:
	case <-ctx.Done():
	}
}

// History returns host metrics for rangeKey, downsampling long sparse ranges.
func (s *MetricsService) History(rangeKey string) (MetricsHistoryResponse, error) {
	spec, err := metricsRangeSpecFor(rangeKey)
	if err != nil {
		return MetricsHistoryResponse{}, err
	}
	if s == nil || s.repo == nil {
		return EmptyMetricsHistory(rangeKey)
	}
	now := s.now()
	since := now.Add(-time.Duration(spec.windowSeconds) * time.Second).Unix()
	records, err := s.repo.ListSystemMetrics(since, 0)
	if err != nil {
		return MetricsHistoryResponse{}, err
	}
	points := make([]MetricPoint, 0, len(records))
	for _, record := range records {
		points = append(points, metricPointFromRecord(record))
	}
	intervalSeconds := spec.baseIntervalSeconds
	if spec.bucketSeconds > 0 && len(points) > maxMetricsPoints {
		points = downsampleMetricPoints(points, spec.bucketSeconds)
		intervalSeconds = spec.bucketSeconds
	}
	return MetricsHistoryResponse{
		Range:           spec.key,
		IntervalSeconds: intervalSeconds,
		Points:          points,
	}, nil
}

func metricPointFromRecord(record sqlite.SystemMetricRecord) MetricPoint {
	return MetricPoint{
		Timestamp:   record.SampledAt,
		Time:        time.Unix(record.SampledAt, 0).Format(metricsTimeLayout),
		CPU:         roundMetricValue(record.CPU),
		Memory:      roundMetricValue(record.Memory),
		Disk:        roundMetricValue(record.Disk),
		MemoryUsed:  record.MemoryUsed,
		MemoryTotal: record.MemoryTotal,
		DiskUsed:    record.DiskUsed,
		DiskTotal:   record.DiskTotal,
	}
}

func roundMetricValue(value float64) float64 {
	return math.Round(value*100) / 100
}

type metricBucket struct {
	firstTimestamp int64
	lastTimestamp  int64
	count          int
	cpuSum         float64
	memorySum      float64
	diskSum        float64
	memoryUsed     uint64
	memoryTotal    uint64
	diskUsed       uint64
	diskTotal      uint64
}

func downsampleMetricPoints(points []MetricPoint, bucketSeconds int) []MetricPoint {
	if bucketSeconds <= 0 || len(points) == 0 {
		return points
	}
	result := make([]MetricPoint, 0, len(points))
	var bucket metricBucket
	var currentBucket int64
	hasBucket := false

	flush := func() {
		if !hasBucket || bucket.count == 0 {
			return
		}
		timestamp := (bucket.firstTimestamp + bucket.lastTimestamp) / 2
		count := float64(bucket.count)
		result = append(result, MetricPoint{
			Timestamp:   timestamp,
			Time:        time.Unix(timestamp, 0).Format(metricsTimeLayout),
			CPU:         roundMetricValue(bucket.cpuSum / count),
			Memory:      roundMetricValue(bucket.memorySum / count),
			Disk:        roundMetricValue(bucket.diskSum / count),
			MemoryUsed:  bucket.memoryUsed,
			MemoryTotal: bucket.memoryTotal,
			DiskUsed:    bucket.diskUsed,
			DiskTotal:   bucket.diskTotal,
		})
	}

	for _, point := range points {
		key := point.Timestamp / int64(bucketSeconds)
		if hasBucket && key != currentBucket {
			flush()
			bucket = metricBucket{}
		}
		if !hasBucket || key != currentBucket {
			currentBucket = key
			hasBucket = true
			bucket.firstTimestamp = point.Timestamp
		}
		bucket.lastTimestamp = point.Timestamp
		bucket.count++
		bucket.cpuSum += point.CPU
		bucket.memorySum += point.Memory
		bucket.diskSum += point.Disk
		bucket.memoryUsed = point.MemoryUsed
		bucket.memoryTotal = point.MemoryTotal
		bucket.diskUsed = point.DiskUsed
		bucket.diskTotal = point.DiskTotal
	}
	flush()
	return result
}
