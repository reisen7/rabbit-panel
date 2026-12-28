import { isAxiosError } from 'axios'
import request, { handleUnauthorized } from '@/utils/request'
import { getTargetNodeId, targetNodeHeaders } from '@/features/node/targetNode'
import type { SystemStats } from './types'

export interface TopContainerStat {
  id: string
  name: string
  image: string
  cpu_percent: number
  memory_usage: number
  memory_limit: number
  memory_percent: number
  has_memory_limit: boolean
}

export interface TopContainersResponse {
  items: TopContainerStat[]
  total_running: number
  sampled_at: string
}

export interface HealthAuditFinding {
  id: string
  rule: string
  severity: 'high' | 'medium' | 'low'
  resource_type: 'container' | 'image' | 'volume'
  target_id: string
  target_name: string
  detail: string
  meta?: string
}

export interface HealthAuditResponse {
  score: number
  summary: {
    high: number
    medium: number
    low: number
    total: number
  }
  findings: HealthAuditFinding[]
  scanned_containers: number
  scanned_at: string
}

export interface DiskUsageCategory {
  count: number
  activeCount: number
  totalSize: number
  reclaimableSize: number
}

export interface DiskUsageSummary {
  images: DiskUsageCategory
  containers: DiskUsageCategory
  volumes: DiskUsageCategory
  buildCache: DiskUsageCategory
  totalSize: number
  reclaimableSize: number
}

export interface BuildCachePruneReport {
  cachesDeleted: string[]
  spaceReclaimed: number
}

export type TopMetric = 'cpu' | 'memory'

export function sortTopContainers(
  items: readonly TopContainerStat[],
  metric: TopMetric,
  limit = 5,
): TopContainerStat[] {
  const sorted = [...items].sort((a, b) => {
    if (metric === 'memory') {
      if (b.memory_usage !== a.memory_usage) return b.memory_usage - a.memory_usage
      if (b.cpu_percent !== a.cpu_percent) return b.cpu_percent - a.cpu_percent
    } else {
      if (b.cpu_percent !== a.cpu_percent) return b.cpu_percent - a.cpu_percent
      if (b.memory_usage !== a.memory_usage) return b.memory_usage - a.memory_usage
    }
    return a.name.localeCompare(b.name)
  })
  return sorted.slice(0, Math.max(0, limit))
}

export const insightsApi = {
  async topContainers(refresh = false, signal?: AbortSignal): Promise<TopContainersResponse> {
    const { data } = await request.get<TopContainersResponse>('/containers/top', {
      headers: { 'X-Target-Node': getTargetNodeId() },
      params: { limit: 20, _t: Date.now(), ...(refresh ? { refresh: 'true' } : {}) },
      signal,
      suppressErrorMessage: true,
    })
    return {
      items: Array.isArray(data?.items) ? data.items : [],
      total_running: Number(data?.total_running ?? 0),
      sampled_at: String(data?.sampled_at ?? ''),
    }
  },

  async healthAudit(signal?: AbortSignal): Promise<HealthAuditResponse> {
    const { data } = await request.get<HealthAuditResponse>('/containers/audit', {
      headers: { 'X-Target-Node': getTargetNodeId() },
      params: { _t: Date.now() },
      signal,
      suppressErrorMessage: true,
    })
    return {
      score: Number(data?.score ?? 100),
      summary: data?.summary ?? { high: 0, medium: 0, low: 0, total: 0 },
      findings: Array.isArray(data?.findings) ? data.findings : [],
      scanned_containers: Number(data?.scanned_containers ?? 0),
      scanned_at: String(data?.scanned_at ?? ''),
    }
  },
}

type StatsResponse = Partial<SystemStats> & Pick<SystemStats, 'cpu' | 'memory' | 'disk' | 'time'> & {
  memory_used?: number
  memory_total?: number
  disk_used?: number
  disk_total?: number
}

function toFiniteNumber(value: unknown): number {
  const num = Number(value ?? 0)
  return Number.isFinite(num) ? num : 0
}

function normalizeDiskUsageCategory(input?: Partial<DiskUsageCategory> | null): DiskUsageCategory {
  return {
    count: toFiniteNumber(input?.count),
    activeCount: toFiniteNumber(input?.activeCount),
    totalSize: toFiniteNumber(input?.totalSize),
    reclaimableSize: toFiniteNumber(input?.reclaimableSize),
  }
}

export const diskUsageApi = {
  async get(signal?: AbortSignal): Promise<DiskUsageSummary> {
    try {
      const { data } = await request.get<Partial<DiskUsageSummary>>('/docker/disk-usage', {
        headers: { 'X-Target-Node': getTargetNodeId() },
        params: { _t: Date.now() },
        signal,
        suppressErrorMessage: true,
      })
      return {
        images: normalizeDiskUsageCategory(data?.images),
        containers: normalizeDiskUsageCategory(data?.containers),
        volumes: normalizeDiskUsageCategory(data?.volumes),
        buildCache: normalizeDiskUsageCategory(data?.buildCache),
        totalSize: toFiniteNumber(data?.totalSize),
        reclaimableSize: toFiniteNumber(data?.reclaimableSize),
      }
    } catch (error) {
      if (!signal?.aborted && isAxiosError(error) && error.response?.status === 401) handleUnauthorized()
      throw error
    }
  },

  async pruneBuildCache(
    all = false,
    nodeId = getTargetNodeId(),
    signal?: AbortSignal,
  ): Promise<BuildCachePruneReport> {
    try {
      const { data } = await request.post<Partial<BuildCachePruneReport>>(
        '/docker/build-cache/prune',
        { all },
        {
          headers: { 'X-Target-Node': nodeId },
          timeout: 65000,
          signal,
          suppressErrorMessage: true,
        },
      )
      return {
        cachesDeleted: Array.isArray(data?.cachesDeleted) ? data.cachesDeleted.map(String) : [],
        spaceReclaimed: toFiniteNumber(data?.spaceReclaimed),
      }
    } catch (error) {
      if (!signal?.aborted && isAxiosError(error) && error.response?.status === 401) handleUnauthorized()
      throw error
    }
  },
}

export const systemApi = {
  async stats(signal?: AbortSignal): Promise<SystemStats> {
    try {
      const { data } = await request.get<StatsResponse>('/system/stats', {
        headers: targetNodeHeaders(),
        params: { _t: Date.now() },
        signal,
        suppressErrorMessage: true,
      })
      if (!data || ![data.cpu, data.memory, data.disk].every(Number.isFinite) || typeof data.time !== 'string') {
        throw new Error('Invalid system statistics')
      }
      return {
        cpu: data.cpu,
        memory: data.memory,
        memoryUsed: data.memory_used ?? data.memoryUsed ?? 0,
        memoryTotal: data.memory_total ?? data.memoryTotal ?? 0,
        disk: data.disk,
        diskUsed: data.disk_used ?? data.diskUsed ?? 0,
        diskTotal: data.disk_total ?? data.diskTotal ?? 0,
        time: data.time,
      }
    } catch (error) {
      if (!signal?.aborted && isAxiosError(error) && error.response?.status === 401) handleUnauthorized()
      throw error
    }
  },
}
