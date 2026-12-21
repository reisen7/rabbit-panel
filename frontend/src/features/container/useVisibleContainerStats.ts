import { onBeforeUnmount, ref, watch } from 'vue'
import { containerApi } from './api'
import { containerRowKey } from './overview'
import type { useContainerStore } from './store'
import type { ContainerStats } from './types'

const STATS_BATCH_SIZE = 5

export function useVisibleContainerStats(store: ReturnType<typeof useContainerStore>) {
  const containerStats = ref<Record<string, ContainerStats | null>>({})
  const loadingStats = ref<Record<string, boolean>>({})
  let statsSeq = 0
  let controller: AbortController | undefined

  function cancelStats() {
    statsSeq++
    controller?.abort()
    controller = undefined
    containerStats.value = {}
    loadingStats.value = {}
  }

  const visibleRows = () => store.paginatedContainers
  watch(visibleRows, cancelStats, { flush: 'sync' })

  watch(visibleRows, async containers => {
    const running = containers.filter(container => container.state === 'running')
    if (!running.length) return
    const seq = statsSeq
    const { signal } = (controller = new AbortController())
    loadingStats.value = Object.fromEntries(running.map(row => [containerRowKey(row.nodeId, row.id), true]))

    for (let index = 0; index < running.length && seq === statsSeq; index += STATS_BATCH_SIZE) {
      await Promise.all(running.slice(index, index + STATS_BATCH_SIZE).map(async ({ id, nodeId }) => {
        const key = containerRowKey(nodeId, id)
        let stats: ContainerStats | null = null
        try {
          stats = await containerApi.getStats(id, { signal, headers: { 'X-Target-Node': nodeId } })
        } catch {
          // A missing sample is shown as a dash.
        }
        if (seq !== statsSeq) return
        containerStats.value[key] = stats
        loadingStats.value[key] = false
      }))
    }
    if (seq === statsSeq) controller = undefined
  }, { immediate: true })

  onBeforeUnmount(cancelStats)
  return { containerStats, loadingStats }
}
