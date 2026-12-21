import { onBeforeUnmount, ref, watch } from 'vue'
import { getTargetNodeId } from '@/features/node/targetNode'
import { containerApi } from './api'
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

  const sources = [getTargetNodeId, () => store.containersNodeId, () => store.paginatedContainers] as const
  watch(sources, cancelStats, { flush: 'sync' })

  watch(sources, async ([nodeId, listNodeId, containers]) => {
    // Wait for the selected node's list; a node change can precede its replacement.
    if (nodeId !== listNodeId) return
    const ids = containers.filter(container => container.state === 'running').map(container => container.id)
    if (!ids.length) return

    const seq = statsSeq
    const { signal } = (controller = new AbortController())
    const config = { signal, headers: { 'X-Target-Node': nodeId } }
    loadingStats.value = Object.fromEntries(ids.map(id => [id, true]))

    for (let index = 0; index < ids.length && seq === statsSeq; index += STATS_BATCH_SIZE) {
      await Promise.all(ids.slice(index, index + STATS_BATCH_SIZE).map(async id => {
        let stats: ContainerStats | null = null
        try {
          stats = await containerApi.getStats(id, config)
        } catch {
          // A missing sample is shown as a dash.
        }
        if (seq !== statsSeq) return
        containerStats.value[id] = stats
        loadingStats.value[id] = false
      }))
    }
    if (seq === statsSeq) controller = undefined
  }, { immediate: true })

  onBeforeUnmount(cancelStats)
  return { containerStats, loadingStats }
}
