package tool

import (
	"fmt"
	"math"
	"strconv"
	"strings"
)

// MemInfo 系统内存信息（Used/Total 单位：KB）
type MemInfo struct{ Usage float64; Used uint64; Total uint64 }

// DiskInfo 磁盘使用信息（Used/Total 单位：KB）
type DiskInfo struct{ Usage float64; Used uint64; Total uint64 }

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
	if curTotal <= prevTotal {
		return 0, false
	}
	deltaTotal := curTotal - prevTotal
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
