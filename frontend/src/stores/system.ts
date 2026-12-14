import { defineStore } from 'pinia'
import { ref, reactive } from 'vue'
import { systemApi } from '@/api/system'
import type { SystemStats } from '@/types'

// Polling interval in milliseconds (5 seconds)
const POLLING_INTERVAL = 5000

/**
 * System store
 * Manages system statistics with automatic polling
 */
export const useSystemStore = defineStore('system', () => {
  // State
  const stats = reactive<SystemStats>({
    cpu: 0,
    memory: 0,
    memoryUsed: 0,
    memoryTotal: 0,
    disk: 0,
    diskUsed: 0,
    diskTotal: 0,
    time: '',
  })
  
  const loading = ref(false)
  const error = ref<string | null>(null)
  
  // Polling timer & subscriber ref-count
  let pollingTimer: ReturnType<typeof setInterval> | null = null
  let pollingSubscribers = 0
  let inFlight: Promise<void> | null = null

  /**
   * Fetch system statistics from API (deduplicates concurrent in-flight requests)
   */
  async function fetchStats(): Promise<void> {
    if (inFlight) return inFlight

    inFlight = (async () => {
      try {
        loading.value = true
        error.value = null

        const data = await systemApi.stats() as SystemStats & {
          memory_used?: number
          memory_total?: number
          disk_used?: number
          disk_total?: number
        }

        stats.cpu = data.cpu ?? 0
        stats.memory = data.memory ?? 0
        stats.memoryUsed = data.memory_used ?? data.memoryUsed ?? 0
        stats.memoryTotal = data.memory_total ?? data.memoryTotal ?? 0
        stats.disk = data.disk ?? 0
        stats.diskUsed = data.disk_used ?? data.diskUsed ?? 0
        stats.diskTotal = data.disk_total ?? data.diskTotal ?? 0
        stats.time = data.time ?? ''
      } catch (e) {
        error.value = e instanceof Error ? e.message : 'Failed to fetch system stats'
        // Don't reset stats on error, keep last known values
      } finally {
        loading.value = false
        inFlight = null
      }
    })()

    return inFlight
  }

  /**
   * Start automatic polling for system stats (reference-counted across subscribers
   * so unmounting Dashboard does not stop header SystemMonitor polling).
   */
  function startPolling(): void {
    pollingSubscribers += 1
    void fetchStats()

    if (!pollingTimer) {
      pollingTimer = setInterval(() => {
        void fetchStats()
      }, POLLING_INTERVAL)
    }
  }

  /**
   * Stop automatic polling for one subscriber; clears the timer only when no subscribers remain.
   */
  function stopPolling(force = false): void {
    pollingSubscribers = force ? 0 : Math.max(0, pollingSubscribers - 1)
    if (pollingSubscribers === 0 && pollingTimer) {
      clearInterval(pollingTimer)
      pollingTimer = null
    }
  }

  return {
    // State
    stats,
    loading,
    error,
    // Actions
    fetchStats,
    startPolling,
    stopPolling,
  }
})
