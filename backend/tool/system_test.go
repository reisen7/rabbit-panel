package tool

import (
	"runtime"
	"testing"
)

func TestSystemStats(t *testing.T) {
	cpu, cpuErr := GetCPUUsage()
	mem, memErr := GetMemoryUsage()
	disk, diskErr := GetDiskUsage()

	if runtime.GOOS != "linux" && runtime.GOOS != "windows" {
		if cpuErr == nil || memErr == nil || diskErr == nil {
			t.Fatal("expected errors on unsupported platform")
		}
		return
	}

	if cpuErr != nil {
		t.Fatalf("GetCPUUsage: %v", cpuErr)
	}
	if memErr != nil {
		t.Fatalf("GetMemoryUsage: %v", memErr)
	}
	if diskErr != nil {
		t.Fatalf("GetDiskUsage: %v", diskErr)
	}

	if cpu < 0 || cpu > 100 {
		t.Errorf("cpu usage out of range: %v", cpu)
	}
	if mem.Usage <= 0 || mem.Usage > 100 || mem.Total == 0 {
		t.Errorf("bad memory info: %+v", mem)
	}
	if disk.Usage <= 0 || disk.Usage > 100 || disk.Total == 0 {
		t.Errorf("bad disk info: %+v", disk)
	}
	t.Logf("cpu=%.1f%% mem=%.1f%% (%d/%dKB) disk=%.1f%% (%d/%dKB)",
		cpu, mem.Usage, mem.Used, mem.Total, disk.Usage, disk.Used, disk.Total)
}

func TestParseProcStatCPUAndDelta(t *testing.T) {
	total1, idle1, err := parseProcStatCPU("cpu  100 10 50 800 40 0 0 0 0 0")
	if err != nil {
		t.Fatalf("parseProcStatCPU: %v", err)
	}
	if total1 != 1000 || idle1 != 840 {
		t.Fatalf("got total=%d idle=%d, want 1000/840", total1, idle1)
	}

	// 增加 200 总时间片，其中 50 空闲 -> 瞬时利用率应为 75%
	total2, idle2, err := parseProcStatCPU("cpu  200 10 100 840 50 0 0 0")
	if err != nil {
		t.Fatalf("parseProcStatCPU #2: %v", err)
	}
	usage, ok := calcCPUDelta(total1, idle1, total2, idle2)
	if !ok {
		t.Fatal("expected valid delta")
	}
	if usage < 74.9 || usage > 75.1 {
		t.Fatalf("expected ~75%% usage, got %.2f%%", usage)
	}

	if _, ok := calcCPUDelta(1000, 500, 1000, 500); ok {
		t.Fatal("zero delta should report ok=false")
	}
	if _, _, err := parseProcStatCPU("invalid line"); err == nil {
		t.Fatal("expected error for invalid /proc/stat line")
	}
}
