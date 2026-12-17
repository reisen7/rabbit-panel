//go:build linux

package tool

import (
	"bufio"
	"fmt"
	"math"
	"os"
	"strings"
	"syscall"
)

// Linux /proc/stat 常见 USER_HZ=100（1 tick = 10ms），至少累积 10 ticks（100ms CPU 时间）
// 且配合 1s 最小采样间隔，避免 /api/system/stats 与 /api/nodes 并发调用造成单 tick 假 100% 飙升。
var linuxCPUSampler = newCPUDeltaSampler(10, readProcStatCPU)

func readProcStatCPU() (total, idle uint64, err error) {
	file, err := os.Open("/proc/stat")
	if err != nil {
		return 0, 0, err
	}
	defer file.Close()

	scanner := bufio.NewScanner(file)
	if !scanner.Scan() {
		if scanErr := scanner.Err(); scanErr != nil {
			return 0, 0, scanErr
		}
		return 0, 0, fmt.Errorf("cannot read /proc/stat")
	}
	return parseProcStatCPU(scanner.Text())
}

// GetCPUUsage 通过两次 /proc/stat 采样差值获取瞬时 CPU 使用率，避免返回开机以来的累计均值或短间隔抖动。
func GetCPUUsage() (float64, error) {
	return linuxCPUSampler.Sample()
}

// GetMemoryUsage 获取内存使用率
func GetMemoryUsage() (MemInfo, error) {
	file, err := os.Open("/proc/meminfo")
	if err != nil {
		return MemInfo{}, err
	}
	defer file.Close()

	var total, free, available, buffers, cached uint64
	scanner := bufio.NewScanner(file)
	for scanner.Scan() {
		line := scanner.Text()
		if strings.HasPrefix(line, "MemTotal:") {
			fmt.Sscanf(line, "MemTotal: %d kB", &total)
		} else if strings.HasPrefix(line, "MemFree:") {
			fmt.Sscanf(line, "MemFree: %d kB", &free)
		} else if strings.HasPrefix(line, "MemAvailable:") {
			fmt.Sscanf(line, "MemAvailable: %d kB", &available)
		} else if strings.HasPrefix(line, "Buffers:") {
			fmt.Sscanf(line, "Buffers: %d kB", &buffers)
		} else if strings.HasPrefix(line, "Cached:") {
			fmt.Sscanf(line, "Cached: %d kB", &cached)
		}
	}

	if total == 0 {
		return MemInfo{}, fmt.Errorf("cannot read memory info")
	}

	used := total - available
	if available == 0 {
		used = total - free - buffers - cached
	}

	usage := 100.0 * float64(used) / float64(total)
	if usage < 0 {
		usage = 0
	}
	if usage > 100 {
		usage = 100
	}

	return MemInfo{Usage: math.Round(usage*10) / 10, Used: used, Total: total}, nil
}

// GetDiskUsage 通过 syscall.Statfs 直接读取根分区容量，避免频繁 fork/exec df 子进程。
func GetDiskUsage() (DiskInfo, error) {
	var stat syscall.Statfs_t
	if err := syscall.Statfs("/", &stat); err != nil {
		return DiskInfo{}, err
	}
	if stat.Bsize <= 0 {
		return DiskInfo{}, fmt.Errorf("invalid statfs block size: %d", stat.Bsize)
	}
	bsize := uint64(stat.Bsize)
	totalBytes := stat.Blocks * bsize
	freeBytes := stat.Bfree * bsize
	availBytes := stat.Bavail * bsize

	var usedBytes uint64
	if totalBytes >= freeBytes {
		usedBytes = totalBytes - freeBytes
	}

	var usage float64
	if denom := usedBytes + availBytes; denom > 0 {
		usage = 100.0 * float64(usedBytes) / float64(denom)
	} else if totalBytes > 0 {
		usage = 100.0 * float64(usedBytes) / float64(totalBytes)
	}
	if usage < 0 {
		usage = 0
	}
	if usage > 100 {
		usage = 100
	}

	return DiskInfo{
		Usage: math.Round(usage*10) / 10,
		Used:  usedBytes / 1024,
		Total: totalBytes / 1024,
	}, nil
}
