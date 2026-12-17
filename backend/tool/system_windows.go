//go:build windows

package tool

import (
	"fmt"
	"math"
	"os"
	"path/filepath"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

var kernel32 = windows.NewLazySystemDLL("kernel32.dll")

// memoryStatusEx 对应 Win32 MEMORYSTATUSEX
type memoryStatusEx struct {
	Length               uint32
	MemoryLoad           uint32
	TotalPhys            uint64
	AvailPhys            uint64
	TotalPageFile        uint64
	AvailPageFile        uint64
	TotalVirtual         uint64
	AvailVirtual         uint64
	AvailExtendedVirtual uint64
}

var windowsCPUSampler = newCPUDeltaSampler(uint64(50*time.Millisecond), readWindowsCPU)

func readWindowsCPU() (total, idle uint64, err error) {
	var idleTime, kernelTime, userTime windows.Filetime
	ret, _, callErr := kernel32.NewProc("GetSystemTimes").Call(
		uintptr(unsafe.Pointer(&idleTime)),
		uintptr(unsafe.Pointer(&kernelTime)),
		uintptr(unsafe.Pointer(&userTime)),
	)
	if ret == 0 {
		return 0, 0, callErr
	}
	idle = uint64(idleTime.Nanoseconds())
	total = uint64(kernelTime.Nanoseconds()) + uint64(userTime.Nanoseconds())
	return total, idle, nil
}

// GetCPUUsage 获取瞬时 CPU 使用率（基于 GetSystemTimes 两次采样差值，1s 最小采样窗口）。
func GetCPUUsage() (float64, error) {
	return windowsCPUSampler.Sample()
}

// GetMemoryUsage 获取内存使用率
func GetMemoryUsage() (MemInfo, error) {
	var status memoryStatusEx
	status.Length = uint32(unsafe.Sizeof(status))
	ret, _, err := kernel32.NewProc("GlobalMemoryStatusEx").Call(
		uintptr(unsafe.Pointer(&status)),
	)
	if ret == 0 {
		return MemInfo{}, err
	}
	if status.TotalPhys == 0 {
		return MemInfo{}, fmt.Errorf("cannot read memory info")
	}

	used := status.TotalPhys - status.AvailPhys
	usage := 100.0 * float64(used) / float64(status.TotalPhys)
	if usage < 0 {
		usage = 0
	}
	if usage > 100 {
		usage = 100
	}
	return MemInfo{Usage: math.Round(usage*10) / 10, Used: used / 1024, Total: status.TotalPhys / 1024}, nil
}

// GetDiskUsage 获取磁盘使用率（工作目录所在卷）
func GetDiskUsage() (DiskInfo, error) {
	wd, err := os.Getwd()
	if err != nil {
		return DiskInfo{}, err
	}
	root, err := windows.UTF16PtrFromString(filepath.VolumeName(wd) + `\`)
	if err != nil {
		return DiskInfo{}, err
	}

	var freeAvail, total, totalFree uint64
	if err := windows.GetDiskFreeSpaceEx(root, &freeAvail, &total, &totalFree); err != nil {
		return DiskInfo{}, err
	}
	if total == 0 {
		return DiskInfo{}, fmt.Errorf("cannot read disk info")
	}

	used := total - totalFree
	usage := 100.0 * float64(used) / float64(total)
	if usage < 0 {
		usage = 0
	}
	if usage > 100 {
		usage = 100
	}
	return DiskInfo{Usage: math.Round(usage*10) / 10, Used: used / 1024, Total: total / 1024}, nil
}
