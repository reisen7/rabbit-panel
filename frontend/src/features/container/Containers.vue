<script setup lang="ts">
import { isAxiosError } from 'axios'
import { ref, onMounted, watch, computed, onUnmounted } from 'vue'
import { Plus, RefreshCw, Search, Monitor, Trash2, Loader2, TriangleAlert, ArrowUpCircle, Network } from 'lucide-vue-next'
import { useRoute, useRouter } from 'vue-router'
import { useContainerStore, type ContainerState, type SortField, type ContainerAction } from './store'
import { useContainerCreateStore } from './createStore'
import { useI18n } from '@/composables/useI18n'
import { useToast } from '@/composables/useToast'
import { reportPruneError } from '@/features/node/pruneError'
import { useConfirm } from '@/composables/useConfirm'
import { getTargetNodeId } from '@/features/node/targetNode'
import { useNodesStore } from '@/features/node/store'
import { handleUnauthorized } from '@/utils/request'
import { useVisibleContainerStats } from './useVisibleContainerStats'
import { useContainerLocation } from './useContainerLocation'
import { useContainerSelection } from './useContainerSelection'
import { containerApi } from './api'
import { buildCloneFormFromInspect } from './clone'
import {
  applyUpgradeToUpdateMap,
  buildUpdateItemMap,
  describeUpdatesSummary,
  extractUpgradeErrorDetail,
  findUpdateItem,
  isPanelContainerProtectedError,
  isUnauthorizedError,
} from './updates'
import type { ContainerUpdateItem, ContainerUpgradeResult } from './types'
import {
  isActionEligible,
  runWithConcurrency,
  summarizeBatchReport,
  summarizeTargetNodes,
  type BatchAction,
  type BatchItemResult,
  type BatchReport,
  type BatchTarget,
} from './batch'
import { containerLocation, type ContainerDialogAction } from './location'
import { containerRowKey, type ContainerRow } from './overview'
import { formatBytes } from '@/utils/format'
import ContainerActions from './components/ContainerActions.vue'
import ContainerBatchBar from './components/ContainerBatchBar.vue'
import ContainerBatchResults from './components/ContainerBatchResults.vue'
import ContainerExportDialog from './components/ContainerExportDialog.vue'
import CreateContainerDialog from './components/CreateContainerDialog.vue'
import DockerRunDialog from './components/DockerRunDialog.vue'
import ContainerLogsDialog from './components/ContainerLogsDialog.vue'
import ContainerTerminal from './components/ContainerTerminal.vue'
import FileExplorer from './components/FileExplorer.vue'
import ContainerConfig from './components/ContainerConfig.vue'
import ContainerOverviewFilters from './components/ContainerOverviewFilters.vue'
import PortMapDialog from './components/PortMapDialog.vue'
import DataPagination from '@/components/common/DataPagination.vue'
import LoadingOverlay from '@/components/common/LoadingOverlay.vue'
import SortableTableHead from '@/components/common/SortableTableHead.vue'
import { Badge } from '@/components/ui/badge'
import { Button } from '@/components/ui/button'
import { Checkbox } from '@/components/ui/checkbox'
import { Input } from '@/components/ui/input'
import {
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from '@/components/ui/select'
import {
  Table,
  TableBody,
  TableCell,
  TableHead,
  TableHeader,
  TableRow,
} from '@/components/ui/table'

const { t } = useI18n()
const route = useRoute()
const router = useRouter()
const containerStore = useContainerStore()
const nodes = useNodesStore()
const toast = useToast()
const { confirm } = useConfirm()

const { containerStats, loadingStats } = useVisibleContainerStats(containerStore)

function formatMemory(bytes: number): string {
  if (bytes === 0) return '-'
  const mb = bytes / 1024 / 1024
  if (mb >= 1024) {
    return `${(mb / 1024).toFixed(1)} GB`
  }
  return `${mb.toFixed(0)} MB`
}

function hasCpuStats(containerId: string): boolean {
  const stats = containerStats.value[containerId]
  return !!stats && typeof stats.cpu_percent === 'number' && Number.isFinite(stats.cpu_percent)
}

function hasMemoryStats(containerId: string): boolean {
  const stats = containerStats.value[containerId]
  return !!stats && typeof stats.memory_usage === 'number' && Number.isFinite(stats.memory_usage)
}

const windowWidth = ref(window.innerWidth)
const isMobile = computed(() => windowWidth.value < 768)
const isCompactTable = computed(() => windowWidth.value < 1440)

function handleResize() {
  windowWidth.value = window.innerWidth
}

onMounted(() => {
  window.addEventListener('resize', handleResize)
})

onUnmounted(() => {
  window.removeEventListener('resize', handleResize)
  cloneSeq++
  pendingCloneKey = ''
  resetUpdateState()
})

const statusFilterValue = ref<ContainerState>(containerStore.statusFilter)
const currentPageValue = ref(containerStore.currentPage)
const pageSizeValue = ref(containerStore.pageSize)

const containerCreateStore = useContainerCreateStore()

const showCreateDialog = ref(false)
const showPortMapDialog = ref(false)
const showDockerRunDialog = ref(false)
const dockerRunNodeId = ref('')

function openDockerRunDialog() {
  dockerRunNodeId.value = getTargetNodeId()
  showDockerRunDialog.value = true
}

function openPortMapDialog() {
  showPortMapDialog.value = true
}

function handlePortMapLocate(payload: {
  nodeId: string
  containerId: string
  containerName: string
  allNodes: boolean
}) {
  showPortMapDialog.value = false
  void router.push(containerLocation(payload.nodeId, payload.containerId, payload.containerName, 'locate'))
}

watch(
  () => route.query.ports,
  (ports) => {
    if (ports !== '1') return
    openPortMapDialog()
    const query = { ...route.query }
    delete query.ports
    void router.replace({ query, hash: route.hash })
  },
  { immediate: true },
)

const showLogsDialog = ref(false)
const showTerminalDialog = ref(false)
const showFilesDialog = ref(false)
const showConfigDialog = ref(false)
const showExportDialog = ref(false)
const showBatchResults = ref(false)
const lastBatchReport = ref<BatchReport | null>(null)

const selectedContainer = ref<ContainerRow>()
const selectedContainerId = computed(() => selectedContainer.value?.id ?? '')
const selectedContainerName = computed(() => selectedContainer.value?.name ?? '')
const selectedNodeId = computed(() => selectedContainer.value?.nodeId ?? '')
const selectedNodeName = computed(() => {
  const row = selectedContainer.value
  if (!row) return ''
  if (row.nodeName) return row.nodeName
  if (!row.nodeId) return t('node.master')
  return nodes.getNodeById(row.nodeId)?.name || row.nodeId
})
const dialogs = {
  logs: showLogsDialog,
  terminal: showTerminalDialog,
  files: showFilesDialog,
  config: showConfigDialog,
  export: showExportDialog,
}

type LocalRowDialogAction = ContainerDialogAction | 'export'

function openRowDialog(action: LocalRowDialogAction, row: ContainerRow) {
  for (const dialog of Object.values(dialogs)) dialog.value = false
  selectedContainer.value = row
  dialogs[action].value = true
}

const { highlighted } = useContainerLocation(openRowDialog)
const rowKey = (row: ContainerRow) => containerRowKey(row.nodeId, row.id)

const selection = useContainerSelection(
  computed(() => containerStore.displayRows),
  computed(() => containerStore.paginatedContainers),
)

let batchSeq = 0
let cloneSeq = 0
let pendingCloneKey = ''

const checkingUpdates = ref(false)
const updateItems = ref<Map<string, ContainerUpdateItem>>(new Map())
const upgradeBusyKey = ref('')
const upgradingKey = ref('')
let updatesAbort: AbortController | null = null
let updatesSeq = 0

function resetUpdateState() {
  updatesSeq++
  updatesAbort?.abort()
  updatesAbort = null
  checkingUpdates.value = false
  updateItems.value = new Map()
  upgradeBusyKey.value = ''
  upgradingKey.value = ''
}

function updateItemFor(containerId: string): ContainerUpdateItem | undefined {
  return findUpdateItem(updateItems.value, containerId)
}

function isUpgradeTargetStale(startAllNodes: boolean, targetNode: string): boolean {
  if (containerStore.allNodes !== startAllNodes) return true
  return !startAllNodes && getTargetNodeId() !== targetNode
}

async function handleCheckUpdates() {
  if (checkingUpdates.value || containerStore.allNodes) return
  updatesAbort?.abort()
  const controller = new AbortController()
  updatesAbort = controller
  const seq = ++updatesSeq
  const nodeId = getTargetNodeId()
  checkingUpdates.value = true
  try {
    const response = await containerApi.checkUpdates({ refresh: true, nodeId, signal: controller.signal })
    if (seq !== updatesSeq || controller.signal.aborted) return
    if (nodeId !== getTargetNodeId() || containerStore.allNodes) return
    updateItems.value = buildUpdateItemMap(response.items)
    const notice = describeUpdatesSummary(response.items, response.summary)
    if (notice.level === 'success') toast.success(t(notice.key, notice.params))
    else toast.info(t(notice.key, notice.params))
  } catch (error) {
    if (seq !== updatesSeq || controller.signal.aborted) return
    if (nodeId !== getTargetNodeId() || containerStore.allNodes) return
    if (isUnauthorizedError(error)) return
    toast.error(t('container.updates.checkFailed'))
  } finally {
    if (seq === updatesSeq) {
      checkingUpdates.value = false
      if (updatesAbort === controller) updatesAbort = null
    }
  }
}

async function handleUpgradeContainer(row: ContainerRow, item: ContainerUpdateItem) {
  if (item.isSelf) {
    toast.warning(t('container.updates.selfProtected'))
    return
  }
  if (containerStore.isBatchBusy || upgradeBusyKey.value) return
  const targetNode = row.nodeId
  const startAllNodes = containerStore.allNodes
  const key = rowKey(row)
  upgradeBusyKey.value = key
  try {
    const confirmed = await confirm({
      title: t('container.updates.upgradeTitle'),
      description: t('container.updates.upgradeConfirm', { image: row.image, name: row.name }),
      confirmText: t('container.updates.upgradeAction'),
      cancelText: t('common.cancel'),
      destructive: true,
    })
    if (!confirmed) return
    if (isUpgradeTargetStale(startAllNodes, targetNode)) return

    upgradingKey.value = key
    let result: ContainerUpgradeResult
    try {
      result = await containerApi.upgrade(row.id, targetNode)
    } catch (error) {
      if (isUnauthorizedError(error)) return
      if (isPanelContainerProtectedError(error)) {
        toast.warning(t('container.updates.selfProtected'))
        return
      }
      toast.error(extractUpgradeErrorDetail(error) || t('container.updates.upgradeFailed'))
      return
    }
    if (isUpgradeTargetStale(startAllNodes, targetNode)) return
    if (result.warning) toast.warning(result.warning)
    else if (!result.updated) toast.info(t('container.updates.upgradeAlreadyLatest', { name: row.name }))
    else toast.success(t('container.updates.upgradeSuccess', { name: row.name }))
    updateItems.value = applyUpgradeToUpdateMap(updateItems.value, row.id, item, result)
    upgradingKey.value = ''
    await containerStore.refreshDisplayedList(true)
  } finally {
    upgradingKey.value = ''
    if (upgradeBusyKey.value === key) upgradeBusyKey.value = ''
  }
}

function resolveRowNodeName(row: Pick<ContainerRow, 'nodeId' | 'nodeName'>): string {
  if (row.nodeName) return row.nodeName
  if (!row.nodeId) return t('node.master')
  return nodes.getNodeById(row.nodeId)?.name || row.nodeId
}

const selectedNodeSummaries = computed(() =>
  summarizeTargetNodes(
    selection.selectedRows.value.map((row) => ({
      nodeId: row.nodeId,
      nodeName: resolveRowNodeName(row),
    })),
  ),
)

const unavailableOverviewNodeIds = computed(() => {
  if (!containerStore.allNodes) return new Set<string>()
  const masterId = containerStore.overviewNodes.find((n) => n.mode === 'master')?.node_id
  const bad = new Set<string>()
  for (const node of containerStore.overviewWarnings) {
    bad.add(node.node_id === masterId ? '' : node.node_id)
  }
  return bad
})

function batchActionLabel(action: BatchAction): string {
  switch (action) {
    case 'start':
      return t('container.start')
    case 'stop':
      return t('container.stop')
    case 'restart':
      return t('container.restart')
    case 'remove':
      return t('common.delete')
  }
}

async function handleBatchAction(action: BatchAction) {
  if (containerStore.isBatchBusy || selection.selectedCount.value === 0) return
  const runSeq = ++batchSeq
  const startAllNodes = containerStore.allNodes
  const startNodeId = getTargetNodeId()
  const snapshot = [...selection.selectedRows.value]

  containerStore.setBatchPhase('checking', action)

  const preSkipped: BatchItemResult[] = []
  const candidates: BatchTarget[] = []
  const unavailableNodes = unavailableOverviewNodeIds.value

  for (const row of snapshot) {
    const target: BatchTarget = {
      key: containerRowKey(row.nodeId, row.id),
      rowId: row.id,
      fullId: row.id,
      name: row.name,
      nodeId: row.nodeId,
      nodeName: resolveRowNodeName(row),
      state: row.state,
    }
    if (unavailableNodes.has(row.nodeId)) {
      preSkipped.push({ target, status: 'skipped', reason: 'unavailable' })
      continue
    }
    if (!isActionEligible(row.state, action)) {
      preSkipped.push({ target, status: 'skipped', reason: 'notApplicable' })
      continue
    }
    if (containerStore.getContainerAction(row.id, row.nodeId) !== undefined) {
      preSkipped.push({ target, status: 'skipped', reason: 'busy' })
      continue
    }
    candidates.push(target)
  }

  let executable: BatchTarget[] = []
  const destructive = action !== 'start'

  if (destructive && candidates.length > 0) {
    let unauthorized = false
    const controller = new AbortController()
    const inspected = await runWithConcurrency(
      candidates,
      4,
      async (target): Promise<
        | { ok: true; target: BatchTarget }
        | { ok: false; result: BatchItemResult }
      > => {
        try {
          const config = await containerApi.inspect(target.rowId, target.nodeId, {
            signal: controller.signal,
            timeout: 5000,
            suppressErrorMessage: true,
          })
          if (config.isSelf === true) {
            return { ok: false, result: { target, status: 'skipped', reason: 'protected' } }
          }
          if (typeof config.isSelf !== 'boolean') {
            return { ok: false, result: { target, status: 'skipped', reason: 'unavailable' } }
          }
          if (!config.fullId || !config.fullId.startsWith(target.rowId)) {
            return { ok: false, result: { target, status: 'skipped', reason: 'identityChanged' } }
          }
          return { ok: true, target: { ...target, fullId: config.fullId } }
        } catch (error) {
          if (isUnauthorizedError(error)) {
            if (!unauthorized) {
              unauthorized = true
              controller.abort()
              handleUnauthorized()
            }
            return { ok: false, result: { target, status: 'skipped', reason: 'unauthorized' } }
          }
          const msg = isAxiosError<{ error?: string }>(error)
            ? (error.response?.data?.error || error.message)
            : (error instanceof Error ? error.message : t('container.batch.nodeUnavailable'))
          return { ok: false, result: { target, status: 'failed', reason: String(msg).slice(0, 240) } }
        }
      },
      () => unauthorized,
    )

    if (unauthorized || runSeq !== batchSeq) {
      containerStore.setBatchPhase('idle', null)
      return
    }

    for (const item of inspected) {
      if (!item) continue
      if (item.ok) executable.push(item.target)
      else preSkipped.push(item.result)
    }
  } else {
    executable = candidates
  }

  if (runSeq !== batchSeq || containerStore.allNodes !== startAllNodes || (!startAllNodes && getTargetNodeId() !== startNodeId)) {
    containerStore.setBatchPhase('idle', null)
    return
  }

  if (executable.length === 0) {
    lastBatchReport.value = summarizeBatchReport(action, preSkipped)
    toast.warning(t('container.batch.noEligible'))
    containerStore.setBatchPhase('idle', null)
    return
  }

  const nodeSummaryText = summarizeTargetNodes(executable)
    .map((n) => `${n.displayName}: ${n.count}`)
    .join(' / ')
  const hasRunningRemove = action === 'remove' && executable.some((item) => item.state === 'running')
  const baseConfirmKey =
    action === 'start'
      ? 'container.batch.confirmStart'
      : action === 'stop'
        ? 'container.batch.confirmStop'
        : action === 'restart'
          ? 'container.batch.confirmRestart'
          : hasRunningRemove
            ? 'container.batch.confirmDeleteRunning'
            : 'container.batch.confirmDelete'

  const lines = [
    t(baseConfirmKey, { count: executable.length }),
    nodeSummaryText,
  ]
  if (preSkipped.length > 0) {
    lines.push(t('container.batch.confirmExcluded', { count: preSkipped.length }))
  }

  containerStore.setBatchPhase('confirming', action)
  const confirmed = await confirm({
    title: t('common.confirm'),
    description: lines.join('\n'),
    confirmText: t('common.confirm'),
    cancelText: t('common.cancel'),
    destructive,
  })

  if (!confirmed || runSeq !== batchSeq || containerStore.allNodes !== startAllNodes || (!startAllNodes && getTargetNodeId() !== startNodeId)) {
    containerStore.setBatchPhase('idle', null)
    return
  }

  const outcome = await containerStore.performBatchAction(action, executable, preSkipped)
  if (outcome.unauthorized) return

  lastBatchReport.value = outcome.report
  if (runSeq === batchSeq) {
    selection.removeKeys(outcome.report.succeededKeys)
  }

  const hasIssues = outcome.report.failed > 0 || outcome.report.unconfirmed > 0 || outcome.report.skipped > 0
  if (!hasIssues) {
    toast.success(
      t('container.batch.summarySuccess', {
        action: batchActionLabel(action),
        count: outcome.report.succeeded,
      }),
    )
  } else {
    toast.warning(
      t('container.batch.summaryPartial', {
        total: outcome.report.total,
        succeeded: outcome.report.succeeded,
        failed: outcome.report.failed + outcome.report.unconfirmed,
        skipped: outcome.report.skipped,
      }),
    )
    if (outcome.report.failed > 0 || outcome.report.unconfirmed > 0) {
      showBatchResults.value = true
    }
  }
  if (outcome.refreshFailed) {
    toast.warning(t('container.batch.refreshFailed'))
  }
}

watch(() => containerStore.statusFilter, (val) => { statusFilterValue.value = val })
watch(() => containerStore.currentPage, (val) => { currentPageValue.value = val })
watch(() => containerStore.pageSize, (val) => { pageSizeValue.value = val })

function handleStatusFilter(value: ContainerState) {
  containerStore.setStatusFilter(value)
}

function handleSortChange(prop: string, order: 'ascending' | 'descending') {
  if (prop && order) {
    const field = prop as SortField
    containerStore.sortField = field
    containerStore.sortOrder = order === 'ascending' ? 'asc' : 'desc'
  }
}

function handlePageChange(page: number) {
  containerStore.setPage(page)
}

function handlePageSizeChange(size: number) {
  containerStore.setPageSize(size)
}

async function handleRefresh() {
  await containerStore.refreshDisplayedList(true)
}

function switchView(overview: boolean) {
  if (containerStore.allNodes === overview) return
  containerStore.setOverview(overview)
  void containerStore.refreshDisplayedList()
}

async function handleContainerAction(row: ContainerRow, action: ContainerAction) {
  try {
    if (await containerStore.performAction(row.id, action, row.nodeId)) toast.success(t('common.success'))
  } catch {
    // Error is handled by request interceptor
  }
}

function handleContainerCreated() {
  void containerStore.refreshDisplayedList()
}

async function handleCloneContainer(row: ContainerRow) {
  if (containerCreateStore.loading) {
    showCreateDialog.value = true
    return
  }
  const key = containerRowKey(row.nodeId, row.id)
  if (pendingCloneKey === key) return
  const requestSeq = ++cloneSeq
  const startAllNodes = containerStore.allNodes
  const startNodeId = getTargetNodeId()
  const nodeId = row.nodeId
  pendingCloneKey = key
  try {
    const inspect = await containerApi.inspect(row.id, nodeId)
    if (requestSeq !== cloneSeq || startAllNodes !== containerStore.allNodes) return
    if (!startAllNodes && getTargetNodeId() !== startNodeId) return
    const { form, clearedHostPortsCount } = buildCloneFormFromInspect(inspect)
    containerCreateStore.requestPrefill(form, {
      nodeId,
      nodeName: resolveRowNodeName(row),
    })
    showCreateDialog.value = true
    if (clearedHostPortsCount > 0) {
      toast.info(t('container.clonePortsCleared', { count: clearedHostPortsCount }))
    }
  } catch (error) {
    if (requestSeq !== cloneSeq) return
    if (isUnauthorizedError(error)) {
      handleUnauthorized()
      return
    }
    if (isAxiosError(error) || (error as { handled?: boolean } | null)?.handled) return
    toast.error(t('container.cloneInspectFailed'))
  } finally {
    if (requestSeq === cloneSeq) pendingCloneKey = ''
  }
}

async function confirmPruneContainers() {
  if (containerStore.loading || containerStore.pruning) return
  const node = getTargetNodeId()
  await containerStore.fetchContainers(true)
  if (node !== getTargetNodeId() || containerStore.loading || containerStore.error) return
  const count = containerStore.stoppedCount
  if (!count) {
    toast.info(t('container.pruneEmpty'))
    return
  }
  const nodeName = nodes.getNodeById(node)?.name || node || t('node.master')
  const ok = await confirm({
    title: t('common.confirm'),
    description: t('container.pruneConfirm', { node: nodeName, count }),
    confirmText: t('common.confirm'),
    cancelText: t('common.cancel'),
    destructive: true,
  })
  if (!ok || node !== getTargetNodeId()) return
  try {
    const result = await containerStore.pruneContainers()
    if (!result) return
    if (result.containersDeleted.length === 0) {
      toast.info(t('container.pruneEmpty'))
      return
    }
    toast.success(t('container.pruneSuccess', {
      count: result.containersDeleted.length,
      size: formatBytes(result.spaceReclaimed),
    }))
  } catch (error) {
    reportPruneError(error, node ? nodeName : null)
  }
}

function getStateTagType(state: string): 'success' | 'destructive' | 'warning' | 'info' {
  switch (state) {
    case 'running':
      return 'success'
    case 'exited':
    case 'dead':
      return 'destructive'
    case 'paused':
      return 'warning'
    default:
      return 'info'
  }
}

function getStateLabel(state: string): string {
  switch (state) {
    case 'running':
      return t('container.running')
    case 'exited':
      return t('container.stopped')
    case 'dead':
      return t('container.dead')
    case 'paused':
      return t('container.paused')
    case 'created':
      return t('container.created')
    case 'restarting':
      return t('container.restarting')
    case 'removing':
      return t('container.removing')
    default:
      return state
  }
}

watch(
  () => containerCreateStore.restorePending,
  (pending) => {
    if (pending) showCreateDialog.value = true
  }
)

watch(
  () => containerCreateStore.prefillSeq,
  () => {
    showCreateDialog.value = true
  }
)

watch(getTargetNodeId, () => {
  batchSeq++
  cloneSeq++
  pendingCloneKey = ''
  resetUpdateState()
  selection.clearSelection()
  if (!containerStore.allNodes) {
    for (const dialog of Object.values(dialogs)) dialog.value = false
  }
})

watch(showCreateDialog, (open) => {
  if (open) {
    cloneSeq++
    pendingCloneKey = ''
  }
})

watch(() => containerStore.allNodes, () => {
  batchSeq++
  cloneSeq++
  pendingCloneKey = ''
  resetUpdateState()
  selection.clearSelection()
})

watch(
  [
    () => containerStore.searchQuery,
    () => containerStore.statusFilter,
    () => containerStore.nodeFilter,
    () => containerStore.imageFilter,
  ],
  () => {
    selection.clearSelection()
  },
)

watch(
  () => containerStore.displayRows,
  (rows) => {
    if (containerStore.displayLoading) return
    if (!containerStore.allNodes && containerStore.error) return
    if (containerStore.allNodes && containerStore.overviewFailed) return
    selection.pruneToRows(rows)
  },
)

onMounted(() => {
  if (containerCreateStore.restorePending) {
    showCreateDialog.value = true
  }
  if (containerCreateStore.pendingPrefill) {
    showCreateDialog.value = true
  }
})
</script>

<template>
  <div class="min-w-0 space-y-5">
    <!-- Header -->
    <div class="flex flex-col sm:flex-row sm:items-center justify-between gap-3">
      <h2 class="text-xl font-semibold tracking-tight">{{ t('container.title') }}</h2>
      <div class="flex flex-wrap items-center gap-2">
        <Button @click="showCreateDialog = true">
          <Plus />
          {{ t('container.create') }}
        </Button>
        <Button variant="outline" @click="openDockerRunDialog">
          <Monitor />
          {{ t('container.dockerRun') }}
        </Button>
        <Button
          variant="outline"
          data-testid="open-port-map-button"
          @click="openPortMapDialog"
        >
          <Network />
          {{ t('container.portMap.action') }}
        </Button>
        <Button
          variant="outline"
          :disabled="checkingUpdates || containerStore.allNodes"
          :title="containerStore.allNodes ? t('container.updates.singleNodeOnly') : undefined"
          data-testid="check-updates-button"
          @click="handleCheckUpdates"
        >
          <Loader2 v-if="checkingUpdates" class="animate-spin" />
          <ArrowUpCircle v-else />
          {{ checkingUpdates ? t('container.updates.checking') : t('container.updates.check') }}
        </Button>
        <Button
          v-if="!containerStore.allNodes"
          variant="outline"
          class="text-amber-700 dark:text-amber-400"
          :disabled="containerStore.stoppedCount === 0 || containerStore.loading || containerStore.pruning"
          @click="confirmPruneContainers"
        >
          <Loader2 v-if="containerStore.pruning" class="animate-spin" />
          <Trash2 v-else />
          {{ containerStore.pruning ? t('image.pruning') : `${t('container.prune')} (${containerStore.stoppedCount})` }}
        </Button>
        <Button variant="outline" :disabled="containerStore.displayLoading" @click="handleRefresh">
          <RefreshCw :class="{ 'animate-spin': containerStore.displayLoading }" />
          {{ t('common.refresh') }}
        </Button>
      </div>
    </div>

    <div v-if="nodes.isMasterMode" class="flex flex-wrap gap-1 rounded-lg border p-1 w-fit">
      <Button size="sm" :variant="containerStore.allNodes ? 'ghost' : 'secondary'"
        :aria-pressed="!containerStore.allNodes" @click="switchView(false)">{{ t('container.currentNode') }}</Button>
      <Button size="sm" :variant="containerStore.allNodes ? 'secondary' : 'ghost'"
        :aria-pressed="containerStore.allNodes" @click="switchView(true)">{{ t('container.overview') }}</Button>
    </div>

    <div v-if="containerStore.allNodes && (containerStore.overviewFailed || containerStore.overviewWarnings.length)"
      role="status" class="flex gap-2 rounded-md border border-amber-500/30 bg-amber-500/10 p-3 text-sm text-amber-800 dark:text-amber-300">
      <TriangleAlert class="mt-0.5 size-4 shrink-0" />
      <div class="min-w-0 [overflow-wrap:anywhere]">
        <p class="font-medium">{{ t(containerStore.overviewFailed ? 'container.overviewLoadFailed' : 'container.overviewIncomplete') }}</p>
        <ul v-if="containerStore.overviewWarnings.length" class="mt-1 space-y-1">
          <li v-for="node in containerStore.overviewWarnings" :key="node.node_id">
            <span class="font-medium">{{ node.node_name || node.node_id }}: </span>
            <span v-if="node.status !== 'online'">{{ t('node.offline') }}</span>
            <span v-else-if="node.error && node.error !== node.docker_error">{{ t('container.nodeQueryFailed', { error: node.error }) }}</span>
            <span v-if="!node.docker_healthy">
              {{ node.status !== 'online' || (node.error && node.error !== node.docker_error) ? ' · ' : '' }}{{ t('container.dockerUnavailable') }}{{ node.docker_error ? `: ${node.docker_error}` : '' }}
            </span>
          </li>
        </ul>
      </div>
    </div>

    <!-- Search and filter bar -->
    <div class="flex flex-col flex-wrap sm:flex-row gap-2">
      <div class="relative w-full sm:w-[300px]">
        <Search class="absolute left-3 top-1/2 -translate-y-1/2 size-4 text-muted-foreground pointer-events-none" />
        <Input
          :model-value="containerStore.searchQuery"
          :placeholder="t(containerStore.allNodes ? 'container.overviewSearch' : 'common.search')"
          class="pl-9 bg-background"
          @update:model-value="(value) => containerStore.setSearch(String(value ?? ''))"
        />
      </div>

      <Select v-model="statusFilterValue" @update:model-value="(v) => handleStatusFilter(v as ContainerState)">
        <SelectTrigger class="w-full sm:w-[160px] bg-background">
          <SelectValue :placeholder="t('common.status')" />
        </SelectTrigger>
        <SelectContent>
          <SelectItem value="all">{{ t(containerStore.allNodes ? 'container.allStatuses' : 'common.all') }}</SelectItem>
          <SelectItem value="running">{{ t('container.running') }}</SelectItem>
          <SelectItem value="exited">{{ t('container.stopped') }}</SelectItem>
          <SelectItem value="paused">{{ t('container.paused') }}</SelectItem>
          <SelectItem value="created">{{ t('container.created') }}</SelectItem>
          <SelectItem value="dead">{{ t('container.dead') }}</SelectItem>
          <SelectItem value="restarting">{{ t('container.restarting') }}</SelectItem>
          <SelectItem value="removing">{{ t('container.removing') }}</SelectItem>
        </SelectContent>
      </Select>
      <ContainerOverviewFilters v-if="containerStore.allNodes" />
    </div>

    <ContainerBatchBar
      :selected-count="selection.selectedCount.value"
      :node-summaries="selectedNodeSummaries"
      :phase="containerStore.batchPhase"
      :active-action="containerStore.batchAction"
      :progress="containerStore.batchProgress"
      :has-details="lastBatchReport !== null"
      @action="handleBatchAction"
      @clear="selection.clearSelection()"
      @open-details="showBatchResults = true"
    />

    <!-- Container table -->
    <div class="relative rounded-lg border bg-card shadow-2xs overflow-hidden">
      <LoadingOverlay :loading="containerStore.displayLoading && containerStore.paginatedContainers.length === 0" />
      <Table :class="{ 'table-fixed': containerStore.allNodes || isCompactTable }">
        <TableHeader>
          <TableRow>
            <TableHead class="w-9 px-2 text-center">
              <Checkbox
                :model-value="selection.pageSelectionState.value"
                :disabled="containerStore.paginatedContainers.length === 0 || containerStore.isBatchBusy"
                :aria-label="t('container.batch.selectPage')"
                data-testid="select-page-checkbox"
                @update:model-value="(val) => selection.togglePage(val === true)"
              />
            </TableHead>
            <SortableTableHead
              v-if="!containerStore.allNodes"
              prop="id"
              :sort-field="containerStore.sortField"
              :sort-order="containerStore.sortOrder"
              class="max-[991px]:hidden"
              :class="{ 'w-[100px]': isCompactTable }"
              @sort="handleSortChange"
            >
              ID
            </SortableTableHead>
            <SortableTableHead
              prop="name"
              :sort-field="containerStore.sortField"
              :sort-order="containerStore.sortOrder"
              @sort="handleSortChange"
            >
              {{ t('common.name') }}
            </SortableTableHead>
            <TableHead v-if="containerStore.allNodes" class="w-1/4 md:w-[14%] overflow-hidden text-ellipsis">{{ t('container.nodeColumn') }}</TableHead>
            <SortableTableHead
              prop="image"
              :sort-field="containerStore.sortField"
              :sort-order="containerStore.sortOrder"
              class="max-[767px]:hidden"
              :class="containerStore.allNodes ? 'md:w-[19%]' : isCompactTable ? 'w-[160px]' : ''"
              @sort="handleSortChange"
            >
              {{ t('container.image') }}
            </SortableTableHead>
            <SortableTableHead
              prop="state"
              :sort-field="containerStore.sortField"
              :sort-order="containerStore.sortOrder"
              :class="containerStore.allNodes ? 'w-[22%] md:w-[12%] max-md:[&_svg]:hidden' : isCompactTable ? 'w-[104px]' : ''"
              @sort="handleSortChange"
            >
              {{ t('common.status') }}
            </SortableTableHead>
            <TableHead v-if="!containerStore.allNodes" class="max-[991px]:hidden" :class="{ 'w-[96px]': isCompactTable }">{{ t('container.ports') }}</TableHead>
            <TableHead class="max-[1199px]:hidden" :class="containerStore.allNodes ? 'w-[8%]' : isCompactTable ? 'w-[68px]' : ''">CPU</TableHead>
            <TableHead class="max-[1199px]:hidden" :class="containerStore.allNodes ? 'w-[13%]' : isCompactTable ? 'w-[120px]' : ''">{{ t('system.memory') }}</TableHead>
            <SortableTableHead
              v-if="!containerStore.allNodes"
              prop="created"
              :sort-field="containerStore.sortField"
              :sort-order="containerStore.sortOrder"
              class="hidden min-[1440px]:table-cell"
              @sort="handleSortChange"
            >
              {{ t('common.time') }}
            </SortableTableHead>
            <TableHead class="text-right" :class="containerStore.allNodes ? 'w-12 md:w-28' : isCompactTable ? 'w-[104px]' : 'w-[1%] whitespace-nowrap'">
              <span :class="{ 'max-md:sr-only': containerStore.allNodes }">{{ t('common.actions') }}</span>
            </TableHead>
          </TableRow>
        </TableHeader>
        <TableBody>
          <TableRow v-if="containerStore.paginatedContainers.length === 0">
            <TableCell :colspan="containerStore.allNodes ? 8 : 10" class="h-24 text-center text-muted-foreground">
              <span v-if="!containerStore.displayLoading">{{ t('common.none') }}</span>
            </TableCell>
          </TableRow>
          <TableRow v-for="row in containerStore.paginatedContainers" :key="rowKey(row)" :id="`container-row-${rowKey(row)}`"
            :data-state="selection.isSelected(row) ? 'selected' : undefined"
            :class="{ 'bg-primary/10 ring-1 ring-inset ring-primary/50': highlighted === rowKey(row) }">
            <TableCell class="px-2 text-center">
              <Checkbox
                :model-value="selection.isSelected(row)"
                :disabled="containerStore.isBatchBusy"
                :aria-label="t('container.batch.selectRow', { name: row.name })"
                :data-testid="`select-row-${row.id}`"
                @update:model-value="(val) => selection.setRowSelected(row, val === true)"
              />
            </TableCell>
            <TableCell v-if="!containerStore.allNodes" class="max-[991px]:hidden">
              <span class="block truncate font-mono text-xs text-muted-foreground" :class="{ 'inline-block align-bottom max-w-[88px] 2xl:max-w-[110px]': !isCompactTable }" :title="row.id">
                {{ row.id }}
              </span>
            </TableCell>
            <TableCell>
              <span class="truncate font-medium" :class="containerStore.allNodes || isCompactTable ? 'block' : 'inline-block align-bottom max-w-[120px] 2xl:max-w-[160px]'" :title="row.name">
                {{ row.name }}
              </span>
            </TableCell>
            <TableCell v-if="containerStore.allNodes">
              <span class="block truncate text-xs" :title="row.nodeName">{{ row.nodeName }}</span>
            </TableCell>
            <TableCell class="max-[767px]:hidden">
              <div class="flex min-w-0 flex-wrap items-center gap-1.5">
                <span class="truncate font-mono text-xs" :class="containerStore.allNodes || isCompactTable ? 'block' : 'inline-block align-bottom max-w-[136px] 2xl:max-w-[240px]'" :title="row.image">
                  {{ row.image }}
                </span>
                <template v-if="updateItemFor(row.id)">
                  <template v-if="updateItemFor(row.id)!.status === 'update_available'">
                    <Badge
                      v-if="updateItemFor(row.id)!.isSelf"
                      variant="warning"
                      class="px-1.5 py-0 text-[10px]"
                      :title="t('container.updates.selfProtected')"
                      data-testid="update-self-protected-badge"
                    >
                      {{ t('container.updates.available') }}
                    </Badge>
                    <Button
                      v-else
                      variant="outline"
                      size="sm"
                      class="h-6 gap-1 px-2 text-[11px] text-amber-700 dark:text-amber-400"
                      :disabled="upgradeBusyKey !== '' || containerStore.isBatchBusy"
                      data-testid="upgrade-container-button"
                      @click="handleUpgradeContainer(row, updateItemFor(row.id)!)"
                    >
                      <Loader2 v-if="upgradingKey === rowKey(row)" class="size-3 animate-spin" />
                      {{ upgradingKey === rowKey(row) ? t('container.updates.upgrading') : t('container.updates.available') }}
                    </Button>
                  </template>
                  <Badge
                    v-else-if="updateItemFor(row.id)!.status === 'up_to_date'"
                    variant="success"
                    class="px-1.5 py-0 text-[10px]"
                  >
                    {{ t('container.updates.upToDate') }}
                  </Badge>
                  <Badge
                    v-else-if="updateItemFor(row.id)!.status === 'error'"
                    variant="warning"
                    class="px-1.5 py-0 text-[10px]"
                    :title="updateItemFor(row.id)!.error"
                  >
                    {{ t('container.updates.checkFailed') }}
                  </Badge>
                </template>
              </div>
            </TableCell>
            <TableCell>
              <Badge :variant="getStateTagType(row.state)" :title="getStateLabel(row.state)"
                :class="{ 'max-w-full [&>span]:truncate max-md:px-1': containerStore.allNodes || isCompactTable }">
                <span>{{ getStateLabel(row.state) }}</span>
              </Badge>
            </TableCell>
            <TableCell v-if="!containerStore.allNodes" class="max-[991px]:hidden">
              <span class="truncate font-mono text-xs" :class="isCompactTable ? 'block' : 'inline-block align-bottom max-w-20 2xl:max-w-[190px]'" :title="row.ports">
                {{ row.ports || '-' }}
              </span>
            </TableCell>
            <TableCell class="max-[1199px]:hidden tabular-nums text-xs">
              <template v-if="row.state === 'running'">
                <span v-if="loadingStats[rowKey(row)]" class="text-muted-foreground">...</span>
                <span v-else-if="hasCpuStats(rowKey(row))">{{ containerStats[rowKey(row)]!.cpu_percent.toFixed(1) }}%</span>
                <span v-else class="text-muted-foreground">-</span>
              </template>
              <span v-else class="text-muted-foreground">-</span>
            </TableCell>
            <TableCell class="max-[1199px]:hidden tabular-nums text-xs">
              <template v-if="row.state === 'running'">
                <span v-if="loadingStats[rowKey(row)]" class="text-muted-foreground">...</span>
                <div v-else-if="hasMemoryStats(rowKey(row))" class="whitespace-normal">
                  <span class="inline-block whitespace-nowrap">{{ formatMemory(containerStats[rowKey(row)]!.memory_usage) }}</span>
                  <span v-if="containerStats[rowKey(row)]!.has_memory_limit" class="inline-block text-muted-foreground whitespace-nowrap">
                    / {{ formatMemory(containerStats[rowKey(row)]!.memory_limit) }}
                  </span>
                  <span v-else class="inline-block text-muted-foreground whitespace-nowrap"> / {{ t('config.unlimited') }}</span>
                </div>
                <span v-else class="text-muted-foreground">-</span>
              </template>
              <span v-else class="text-muted-foreground">-</span>
            </TableCell>
            <TableCell v-if="!containerStore.allNodes" class="hidden min-[1440px]:table-cell text-xs text-muted-foreground">
              <span class="inline-block truncate align-bottom max-w-[160px]" :title="row.created">{{ row.created }}</span>
            </TableCell>
            <TableCell class="text-right">
              <ContainerActions
                :container="row"
                :node-id="row.nodeId"
                :node-name="row.nodeName"
                :compact="isMobile || containerStore.allNodes || isCompactTable"
                :icon-only="isMobile && containerStore.allNodes"
                @action="(_, action) => handleContainerAction(row, action)"
                @logs="openRowDialog('logs', row)"
                @terminal="openRowDialog('terminal', row)"
                @files="openRowDialog('files', row)"
                @config="openRowDialog('config', row)"
                @clone="handleCloneContainer(row)"
                @export="openRowDialog('export', row)"
              />
            </TableCell>
          </TableRow>
        </TableBody>
      </Table>
    </div>

    <!-- Pagination -->
    <div class="flex justify-center md:justify-end">
      <DataPagination
        v-model:current-page="currentPageValue"
        v-model:page-size="pageSizeValue"
        :total="containerStore.totalContainers"
        @current-change="handlePageChange"
        @size-change="handlePageSizeChange"
      />
    </div>

    <CreateContainerDialog v-model:visible="showCreateDialog" @created="handleContainerCreated" />
    <PortMapDialog
      v-model:visible="showPortMapDialog"
      :initial-scope="containerStore.allNodes ? 'all' : 'current'"
      @locate="handlePortMapLocate"
    />
    <DockerRunDialog v-model:visible="showDockerRunDialog" :node-id="dockerRunNodeId" @created="handleContainerCreated" />
    <ContainerLogsDialog
      v-model:visible="showLogsDialog"
      :container-id="selectedContainerId"
      :container-name="selectedContainerName"
      :node-id="selectedNodeId"
      :node-name="selectedNodeName"
    />
    <ContainerTerminal
      v-model:visible="showTerminalDialog"
      :container-id="selectedContainerId"
      :container-name="selectedContainerName"
      :node-id="selectedNodeId"
      :node-name="selectedNodeName"
    />
    <FileExplorer
      v-model:visible="showFilesDialog"
      :container-id="selectedContainerId"
      :container-name="selectedContainerName"
      :node-id="selectedNodeId"
      :node-name="selectedNodeName"
    />
    <ContainerConfig
      v-model:visible="showConfigDialog"
      :container-id="selectedContainerId"
      :container-name="selectedContainerName"
      :node-id="selectedNodeId"
      :node-name="selectedNodeName"
      @updated="handleContainerCreated"
    />
    <ContainerExportDialog
      v-model:visible="showExportDialog"
      :container-id="selectedContainerId"
      :container-name="selectedContainerName"
      :node-id="selectedNodeId"
      :node-name="selectedNodeName"
    />
    <ContainerBatchResults
      v-model:visible="showBatchResults"
      :report="lastBatchReport"
    />
  </div>
</template>
