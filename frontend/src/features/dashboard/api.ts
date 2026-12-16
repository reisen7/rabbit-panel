import { isAxiosError } from 'axios'
import request, { handleUnauthorized } from '@/utils/request'
import { targetNodeHeaders } from '@/features/node/targetNode'
import type { SystemStats } from './types'

type StatsResponse = Partial<SystemStats> & Pick<SystemStats, 'cpu' | 'memory' | 'disk' | 'time'> & {
  memory_used?: number
  memory_total?: number
  disk_used?: number
  disk_total?: number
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
