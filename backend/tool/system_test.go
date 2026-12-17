package tool

import (
	"runtime"
	"testing"
	"time"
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

func TestCPUDeltaSampler_PreventsShortIntervalAndSingleJiffy100Spike(t *testing.T) {
	type sample struct{ total, idle uint64 }
	// 场景复现：
	// 1. 首次预热采样得到稳定负载 5.0%（deltaTotal=100, deltaIdle=95）
	// 2. 10ms 后另一接口（如 /api/nodes）紧跟调用，此时计数器只多了 1 个忙 tick（如果直接算差值会飙到 100.0%）
	// 3. 1.2s 后时间片不足 minDeltaTicks（仅增 2 个忙 tick），依然拒绝虚假 100%，保留旧基准继续累积
	// 4. 2.5s 后正常累积 200 ticks（其中 188 idle），准确算出 6.0%
	seq := []sample{
		{10000, 9500}, // warmup #1
		{10100, 9595}, // warmup #2 -> 5.0%
		{10101, 9595}, // 10ms 后若不走缓存会算出 100.0%
		{10102, 9595}, // 1.2s 后仅多 2 ticks（< minDeltaTicks=10），若不拦会算出 100.0%
		{10300, 9783}, // 2.5s 后相对 10100 增 200 ticks、188 idle -> 6.0%
	}
	idx := 0
	now := time.Date(2026, 12, 17, 15, 35, 0, 0, time.UTC)

	sampler := newCPUDeltaSampler(10, func() (uint64, uint64, error) {
		if idx >= len(seq) {
			return seq[len(seq)-1].total, seq[len(seq)-1].idle, nil
		}
		s := seq[idx]
		idx++
		return s.total, s.idle, nil
	})
	sampler.now = func() time.Time { return now }
	sampler.sleep = func(d time.Duration) { now = now.Add(d) }

	// 1. 首次调用预热 -> 5.0%
	u1, err := sampler.Sample()
	if err != nil {
		t.Fatalf("sample #1: %v", err)
	}
	if u1 != 5.0 {
		t.Fatalf("sample #1 = %.1f%%, want 5.0%%", u1)
	}

	// 2. 10ms 后并发接口调用 -> 命中 1s 缓存，直接返回 5.0%，不读取也不破坏基准
	now = now.Add(10 * time.Millisecond)
	u2, err := sampler.Sample()
	if err != nil {
		t.Fatalf("sample #2: %v", err)
	}
	if u2 != 5.0 || idx != 2 {
		t.Fatalf("sample #2 = %.1f%% (reads=%d), want cached 5.0%% (reads=2)", u2, idx)
	}

	// 3. 1.2s 后仅增加 1 tick (<10) -> 拒绝单 jiffy 假 100%，保持 5.0% 且不覆盖基准
	now = now.Add(1200 * time.Millisecond)
	u3, err := sampler.Sample()
	if err != nil {
		t.Fatalf("sample #3: %v", err)
	}
	if u3 != 5.0 {
		t.Fatalf("sample #3 = %.1f%%, want 5.0%% (must ignore 1-tick spike)", u3)
	}

	// 再来一次 2 ticks (<10) -> 仍然保持 5.0%
	now = now.Add(1200 * time.Millisecond)
	u4, err := sampler.Sample()
	if err != nil {
		t.Fatalf("sample #4: %v", err)
	}
	if u4 != 5.0 {
		t.Fatalf("sample #4 = %.1f%%, want 5.0%% (must ignore 2-tick spike)", u4)
	}

	// 4. 正常累积 200 ticks (188 idle) -> 准确算出 6.0%
	now = now.Add(1200 * time.Millisecond)
	u5, err := sampler.Sample()
	if err != nil {
		t.Fatalf("sample #5: %v", err)
	}
	if u5 != 6.0 {
		t.Fatalf("sample #5 = %.1f%%, want 6.0%%", u5)
	}
}
