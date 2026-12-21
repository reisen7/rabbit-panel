import { nextTick, ref, watch } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import { useI18n } from '@/composables/useI18n'
import { useToast } from '@/composables/useToast'
import { useNodesStore } from '@/features/node/store'
import { getTargetNodeId } from '@/features/node/targetNode'
import { useContainerStore } from './store'
import { containerRowKey, type ContainerRow } from './overview'
import { findLocatedContainer, parseContainerLocation, resolveContainerNode, withoutContainerLocation, type ContainerDialogAction } from './location'

export function useContainerLocation(openDialog: (action: ContainerDialogAction, row: ContainerRow) => void) {
  const containers = useContainerStore()
  const nodes = useNodesStore()
  const route = useRoute()
  const router = useRouter()
  const { t } = useI18n()
  const toast = useToast()
  const highlighted = ref('')
  let initialLoad = true

  watch(getTargetNodeId, () => { highlighted.value = '' })
  watch(() => containers.allNodes, () => { highlighted.value = '' })

  async function selectNode(node: string | null, active: () => boolean) {
    if (node === null) return getTargetNodeId()
    if (node || getTargetNodeId()) await nodes.fetchNodes()
    if (!active()) return null
    const target = resolveContainerNode(nodes.nodes, node)
    if (!target) {
      toast.warning(t('container.locateNodeMissing', { node }))
      return null
    }
    if (!target.available) {
      toast.warning(t('container.locateNodeOffline', { node: nodes.getNodeById(target.selectedId)?.name || node }))
      return null
    }
    if (target.selectedId) nodes.setCurrentNode(target.selectedId)
    return target.nodeId
  }

  // Watch query changes so links also work when the container page is already mounted.
  watch(() => route.query, async (query, _, onCleanup) => {
    const location = parseContainerLocation(query)
    const first = initialLoad
    initialLoad = false
    if (!location) {
      if (first) await containers.refreshDisplayedList()
      return
    }
    let active = true
    let clearLocation = true
    onCleanup(() => { active = false })
    try {
      const nodeId = await selectNode(location.node, () => active)
      if (!active) return
      if (nodeId === null || getTargetNodeId() !== nodeId) {
        if (first) void containers.refreshDisplayedList()
        return
      }
      containers.setOverview(false)
      containers.resetFilters()
      const result = await containers.fetchContainers(true)
      if (!active) return
      if (result === 'superseded') {
        // A newer list request won; keep the one-time query for the next attempt.
        clearLocation = false
        return
      }
      if (getTargetNodeId() !== nodeId || containers.allNodes) {
        clearLocation = false
        return
      }
      if (result === 'failed') {
        toast.warning(t('container.locateListFailed'))
        return
      }
      const rows = containers.filteredContainers
      const found = findLocatedContainer(rows, location.id, location.name, location.node === null)
      if (!found) {
        toast.warning(t('container.locateContainerMissing', { name: location.name || location.id }))
        return
      }
      const key = containerRowKey(nodeId, found.id)
      highlighted.value = key
      containers.setPage(Math.floor(rows.indexOf(found) / containers.pageSize) + 1)
      await nextTick()
      if (!active || highlighted.value !== key) return
      document.getElementById(`container-row-${key}`)?.scrollIntoView?.({ block: 'nearest' })
      if (location.action !== 'locate') openDialog(location.action, found)
    } finally {
      if (active && clearLocation) {
        // Using replace keeps the history entry but prevents repeated side effects.
        await router.replace({ query: withoutContainerLocation(query), hash: route.hash })
      }
    }
  }, { immediate: true })

  return { highlighted }
}
