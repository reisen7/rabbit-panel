package container

import (
	"errors"
	"math"

	"github.com/docker/docker/api/types/container"
)

const (
	bytesPerMiB            = 1 << 20
	minMemoryMiB           = 6
	maxMemoryMiB           = math.MaxInt64 / (2 * bytesPerMiB) // allow room for the swap default
	nanoCPUsPerCore        = 1e9
	defaultCPUPeriodMicros = 100_000
	minCPUQuotaMicros      = 1_000
	minCPUCores            = 0.01
	maxCPUCores            = 1_000_000
)

func ConfigCPUs(host *container.HostConfig) float64 {
	if host.NanoCPUs > 0 {
		return float64(host.NanoCPUs) / nanoCPUsPerCore
	}
	if host.CPUQuota <= 0 {
		return 0
	}
	return float64(host.CPUQuota) / float64(cpuPeriodMicros(host))
}

func cpuPeriodMicros(host *container.HostConfig) int64 {
	if host.CPUPeriod > 0 {
		return host.CPUPeriod
	}
	return defaultCPUPeriodMicros
}

// Docker update expects a sparse patch; recreation needs the entire host config.
func (plan *configPlan) prepareResourceLimits() error {
	changes := plan.changes
	if changes.Memory != nil {
		if err := plan.setMemoryMiB(*changes.Memory); err != nil {
			return err
		}
	}
	if changes.CPUs != nil {
		if err := plan.setCPUCores(*changes.CPUs); err != nil {
			return err
		}
	}
	if changes.Restart == nil {
		return nil
	}

	policy := container.RestartPolicyMode(*changes.Restart)
	switch policy {
	case "always", "unless-stopped", "no", "on-failure":
	default:
		return errors.New("重启策略无效")
	}
	// Preserve the retry count when reapplying the same on-failure policy.
	if plan.host.RestartPolicy.Name != policy {
		plan.host.RestartPolicy = container.RestartPolicy{Name: policy}
	}
	plan.liveUpdate.RestartPolicy = plan.host.RestartPolicy
	return nil
}

func (plan *configPlan) setMemoryMiB(limitMiB int64) error {
	if limitMiB != 0 && (limitMiB < minMemoryMiB || limitMiB > maxMemoryMiB) {
		return errors.New("内存应为 0 或至少 6 MiB")
	}
	limit := limitMiB * bytesPerMiB
	host := &plan.host
	if limit > 0 && limit < host.MemoryReservation {
		return errors.New("内存限制低于预留内存")
	}

	// Docker's MemorySwap includes RAM. Matching the old limit means no swap.
	swapDisabled := host.MemorySwap > 0 && host.MemorySwap == host.Memory
	host.Memory = limit
	plan.liveUpdate.Memory = limit
	switch {
	case limit == 0:
		host.MemorySwap = 0
	case swapDisabled:
		host.MemorySwap = limit
	case host.MemorySwap >= 0 && host.MemorySwap < limit:
		host.MemorySwap = 2 * limit
	default:
		return nil
	}
	plan.liveUpdate.MemorySwap = host.MemorySwap
	return nil
}

func (plan *configPlan) setCPUCores(cores float64) error {
	host := &plan.host
	if cores < 0 || cores > maxCPUCores {
		return errors.New("CPU 限制无效")
	}
	if cores == 0 {
		host.NanoCPUs, host.CPUQuota, host.CPUPeriod = 0, 0, 0
		return nil
	}

	// Docker rejects switching between period/quota and NanoCPUs during update.
	usesQuota := host.NanoCPUs == 0 && (host.CPUQuota != 0 || host.CPUPeriod > 0)
	if usesQuota {
		host.CPUPeriod = cpuPeriodMicros(host)
		host.CPUQuota = int64(math.Round(cores * float64(host.CPUPeriod)))
		if host.CPUQuota < minCPUQuotaMicros {
			return errors.New("CPU 配额至少为 1000 微秒")
		}
		plan.liveUpdate.CPUPeriod = host.CPUPeriod
		plan.liveUpdate.CPUQuota = host.CPUQuota
		return nil
	}
	if cores < minCPUCores {
		return errors.New("CPU 限制至少为 0.01 核")
	}
	host.NanoCPUs = int64(math.Round(cores * nanoCPUsPerCore))
	plan.liveUpdate.NanoCPUs = host.NanoCPUs
	return nil
}
