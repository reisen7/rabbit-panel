import { defineStore } from 'pinia'
import { computed, ref, shallowRef, watch } from 'vue'
import { getTargetNodeId } from '@/features/node/targetNode'
import { systemApi } from './api'
import type { SystemStats } from './types'

const POLLING_INTERVAL = 5000
const MAX_SAMPLES = 20
const emptyStats: SystemStats = {
  cpu: 0, memory: 0, memoryUsed: 0, memoryTotal: 0,
  disk: 0, diskUsed: 0, diskTotal: 0, time: '',
}

export const useSystemStore = defineStore('system', () => {
  const history = shallowRef<SystemStats[]>([])
  const stats = computed(() => history.value[history.value.length - 1] ?? emptyStats)
  const hasStats = computed(() => history.value.length > 0)
  const loading = ref(false)
  const error = ref<string | null>(null)

  let pollingTimer: ReturnType<typeof setInterval> | null = null
  let pollingSubscribers = 0
  let controller: AbortController | null = null
  let inFlight: Promise<void> | null = null

  function resetSamples() {
    controller?.abort()
    controller = null
    inFlight = null
    loading.value = false
    error.value = null
    history.value = []
  }

  // The header keeps polling even when Dashboard is unmounted. A switch back to
  // the same node must still invalidate the previous visit's request.
  watch(getTargetNodeId, () => {
    resetSamples()
    if (pollingSubscribers > 0) void fetchStats()
  }, { flush: 'sync' })

  function fetchStats(): Promise<void> {
    if (inFlight) return inFlight
    controller = new AbortController()
    const { signal } = controller
    loading.value = true
    inFlight = systemApi.stats(signal).then(sample => {
      if (signal.aborted) return
      error.value = null
      history.value = [...history.value, sample].slice(-MAX_SAMPLES)
    }).catch(e => {
      if (!signal.aborted) error.value = e instanceof Error ? e.message : 'Failed to fetch system stats'
    }).finally(() => {
      if (signal.aborted) return
      loading.value = false
      inFlight = null
      controller = null
    })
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
    if (pollingSubscribers > 0) return
    if (pollingTimer) clearInterval(pollingTimer)
    pollingTimer = null
    resetSamples()
  }

  return {
    stats,
    hasStats,
    history,
    loading,
    error,
    // Actions
    fetchStats,
    startPolling,
    stopPolling,
  }
})
