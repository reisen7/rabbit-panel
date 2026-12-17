package tool

import (
	"fmt"
	"math"
	"strconv"
	"strings"
	"sync"
	"time"
)

// MemInfo 系统内存信息（Used/Total 单位：KB）
type MemInfo struct{ Usage float64; Used uint64; Total uint64 }

// DiskInfo 磁盘使用信息（Used/Total 单位：KB）
type DiskInfo struct{ Usage float64; Used uint64; Total uint64 }

const (
	defaultCPUMinSampleInterval = time.Second
	defaultCPUWarmupInterval    = 200 * time.Millisecond
)

// cpuDeltaSampler 基于前后两次累计计数器的差值计算瞬时 CPU 使用率。
// 通过最小采样间隔（1s 复用缓存）和最小总时间片阈值，避免并发轮询在极短窗口内
// 落入单个 jiffy 导致虚假 100.0% 飙升。
type cpuDeltaSampler struct {
	mu                sync.Mutex
	minSampleInterval time.Duration
	minDeltaTicks     uint64
	warmupInterval    time.Duration
	now               func() time.Time
	sleep             func(time.Duration)
	read              func() (total, idle uint64, err error)

	initialized bool
	lastTotal   uint64
	lastIdle    uint64
	lastUsage   float64
	lastAt      time.Time
}

func newCPUDeltaSampler(minDeltaTicks uint64, read func() (total, idle uint64, err error)) *cpuDeltaSampler {
	return &cpuDeltaSampler{
		minSampleInterval: defaultCPUMinSampleInterval,
		minDeltaTicks:     minDeltaTicks,
		warmupInterval:    defaultCPUWarmupInterval,
		now:               time.Now,
		sleep:             time.Sleep,
		read:              read,
	}
}

func (s *cpuDeltaSampler) Sample() (float64, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	nowFn := s.now
	if nowFn == nil {
		nowFn = time.Now
	}
	sleepFn := s.sleep
	if sleepFn == nil {
		sleepFn = time.Sleep
	}

	now := nowFn()
	if s.initialized && s.minSampleInterval > 0 && now.Sub(s.lastAt) < s.minSampleInterval {
		return s.lastUsage, nil
	}

	if !s.initialized {
		t1, i1, err := s.read()
		if err != nil {
			return 0, err
		}
		if s.warmupInterval > 0 {
			sleepFn(s.warmupInterval)
		}
		t2, i2, err := s.read()
		if err != nil {
			return 0, err
		}
		usage, ok := calcCPUDeltaMin(t1, i1, t2, i2, 1)
		if !ok && t2 > 0 {
			usage, _ = calcCPUDeltaMin(0, 0, t2, i2, 1)
		}
		s.lastTotal = t2
		s.lastIdle = i2
		s.lastUsage = usage
		s.lastAt = nowFn()
		s.initialized = true
		return usage, nil
	}

	curTotal, curIdle, err := s.read()
	if err != nil {
		return 0, err
	}

	minDelta := s.minDeltaTicks
	if minDelta == 0 {
		minDelta = 1
	}
	if usage, ok := calcCPUDeltaMin(s.lastTotal, s.lastIdle, curTotal, curIdle, minDelta); ok {
		s.lastTotal = curTotal
		s.lastIdle = curIdle
		s.lastUsage = usage
		s.lastAt = now
		return usage, nil
	}
	// 时间片增量不足或计数器未前进时，保留旧基准继续累积，直接返回上次有效值
	return s.lastUsage, nil
}

// parseProcStatCPU 解析 Linux /proc/stat 首行，返回总时间片与空闲时间片（idle + iowait）。
func parseProcStatCPU(line string) (total, idle uint64, err error) {
	fields := strings.Fields(line)
	if len(fields) < 5 || fields[0] != "cpu" {
		return 0, 0, fmt.Errorf("invalid /proc/stat format")
	}
	var vals [8]uint64
	limit := len(fields) - 1
	if limit > len(vals) {
		limit = len(vals)
	}
	for i := 0; i < limit; i++ {
		v, parseErr := strconv.ParseUint(fields[i+1], 10, 64)
		if parseErr != nil {
			return 0, 0, fmt.Errorf("invalid /proc/stat value: %w", parseErr)
		}
		vals[i] = v
		total += v
	}
	// vals: 0=user 1=nice 2=system 3=idle 4=iowait 5=irq 6=softirq 7=steal
	idle = vals[3] + vals[4]
	return total, idle, nil
}

// calcCPUDelta 根据两次 /proc/stat 采样差值计算瞬时 CPU 使用率百分比。
func calcCPUDelta(prevTotal, prevIdle, curTotal, curIdle uint64) (float64, bool) {
	return calcCPUDeltaMin(prevTotal, prevIdle, curTotal, curIdle, 1)
}

func calcCPUDeltaMin(prevTotal, prevIdle, curTotal, curIdle, minDelta uint64) (float64, bool) {
	if curTotal <= prevTotal {
		return 0, false
	}
	deltaTotal := curTotal - prevTotal
	if minDelta > 0 && deltaTotal < minDelta {
		return 0, false
	}
	var deltaIdle uint64
	if curIdle > prevIdle {
		deltaIdle = curIdle - prevIdle
	}
	if deltaIdle > deltaTotal {
		deltaIdle = deltaTotal
	}
	usage := 100.0 * (1.0 - float64(deltaIdle)/float64(deltaTotal))
	if usage < 0 {
		usage = 0
	}
	if usage > 100 {
		usage = 100
	}
	return math.Round(usage*10) / 10, true
}
