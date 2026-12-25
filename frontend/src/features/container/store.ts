import { defineStore } from 'pinia'
import { isAxiosError } from 'axios'
import { getTargetNodeId } from '@/features/node/targetNode'
import { handleUnauthorized } from '@/utils/request'
import { isGatewayInterruption } from '@/utils/gateway'
import { ref, computed } from 'vue'
import { containerApi } from './api'
import type { ContainerInfo, ContainerOverview, ContainerPruneResult } from './types'
import { containerRowKey, filterContainerRows, overviewRows } from './overview'
import {
  runWithConcurrency,
  summarizeBatchReport,
  type BatchAction,
  type BatchItemResult,
  type BatchReport,
  type BatchTarget,
} from './batch'
import { getSavedPageSize, savePageSize } from '@/utils/pagination'

export type ContainerAction = 'start' | 'stop' | 'restart' | 'remove'
export type BatchPhase = 'idle' | 'checking' | 'confirming' | 'running' | 'refreshing'
export interface BatchExecutionOutcome {
  report: BatchReport
  unauthorized: boolean
  refreshFailed: boolean
}
export type ContainerFetchResult = 'applied' | 'superseded' | 'failed'
export type ContainerState = 'all' | ContainerInfo['state']
export type SortField = 'id' | 'name' | 'image' | 'state' | 'created'
export type SortOrder = 'asc' | 'desc'
const PAGE_SIZE_STORAGE_KEY = 'rabbit-page-size-containers'

/**
 * Container store
 * Manages container list with search, filter, sort, and pagination
 */
export const useContainerStore = defineStore('containers', () => {
  // State
  const containers = ref<ContainerInfo[]>([])
  const containersNodeId = ref<string | null>(null)
  const loading = ref(false)
  const error = ref<string | null>(null)
  const busyActions = ref(new Map<string, ContainerAction>())
  const actionInProgress = computed(() => busyActions.value.size > 0)
  const batchPhase = ref<BatchPhase>('idle')
  const batchAction = ref<BatchAction | null>(null)
  const batchProgress = ref({ done: 0, total: 0 })
  const batchNodes = ref(new Set<string>())
  const isBatchBusy = computed(() => batchPhase.value !== 'idle')

  function getContainerAction(containerId: string, nodeId = getTargetNodeId()): ContainerAction | undefined {
    return busyActions.value.get(containerRowKey(nodeId, containerId))
  }
  
  // Search and filter state
  const searchQuery = ref('')
  const statusFilter = ref<ContainerState>('all')
  const allNodes = ref(false)
  const overview = ref<ContainerOverview>({ containers: [], nodes: [] })
  const overviewLoading = ref(false)
  const overviewFailed = ref(false)
  const nodeFilter = ref<string | null>(null)
  const imageFilter = ref<string | null>(null)
  const displayLoading = computed(() => allNodes.value ? overviewLoading.value : loading.value)
  const overviewWarnings = computed(() => overview.value.nodes.filter(
    node => node.status !== 'online' || !node.docker_healthy || node.error,
  ))
  const displayRows = computed(() => {
    if (allNodes.value) return overviewRows(overview.value)
    const nodeId = getTargetNodeId()
    if (containersNodeId.value !== nodeId) return []
    return containers.value.map(row => ({ ...row, nodeId, nodeName: '' }))
  })
  const overviewImages = computed(() => [...new Set(displayRows.value.map(row => row.image))].filter(Boolean).sort())
  
  // Sort state
  const sortField = ref<SortField>('name')
  const sortOrder = ref<SortOrder>('asc')
  
  // Pagination state
  const currentPage = ref(1)
  const pageSize = ref(getSavedPageSize(PAGE_SIZE_STORAGE_KEY))

  // Getters

  /**
   * Filter containers by search query and status
   */
  const filteredContainers = computed(() => {
    const result = filterContainerRows(displayRows.value, {
      keyword: searchQuery.value,
      status: statusFilter.value,
      image: allNodes.value ? imageFilter.value : null,
      includeRow: row => !allNodes.value || nodeFilter.value === null || row.nodeId === nodeFilter.value,
    })

    // Sort
    result.sort((a, b) => {
      let aVal: string | number
      let bVal: string | number

      switch (sortField.value) {
        case 'id':
          aVal = a.id
          bVal = b.id
          break
        case 'name':
          aVal = a.name.toLowerCase()
          bVal = b.name.toLowerCase()
          break
        case 'image':
          aVal = a.image.toLowerCase()
          bVal = b.image.toLowerCase()
          break
        case 'state':
          aVal = a.state
          bVal = b.state
          break
        case 'created':
          aVal = a.created
          bVal = b.created
          break
        default:
          aVal = a.name.toLowerCase()
          bVal = b.name.toLowerCase()
      }

      if (aVal < bVal) return sortOrder.value === 'asc' ? -1 : 1
      if (aVal > bVal) return sortOrder.value === 'asc' ? 1 : -1
      return 0
    })

    return result
  })

  /**
   * Get paginated containers from filtered list
   */
  const paginatedContainers = computed(() => {
    const start = (currentPage.value - 1) * pageSize.value
    const end = start + pageSize.value
    return filteredContainers.value.slice(start, end)
  })

  /**
   * Total number of pages
   */
  const totalPages = computed(() => {
    return Math.ceil(filteredContainers.value.length / pageSize.value) || 1
  })

  /**
   * Total number of filtered containers
   */
  const totalContainers = computed(() => filteredContainers.value.length)
  const pruningNodes = ref(new Set<string>())
  const pruning = computed(() => pruningNodes.value.has(getTargetNodeId()))
  const stoppedCount = computed(
    () => containers.value.filter(c => c.state === 'exited' || c.state === 'created' || c.state === 'dead').length
  )

  // Actions

  let listVersion = 0
  let overviewVersion = 0
  let nodeGeneration = 0

  function prepareNodeSwitch(): void {
    nodeGeneration++
    listVersion++
    loading.value = false
    containersNodeId.value = null
    containers.value = []
    if (!allNodes.value) currentPage.value = 1
    error.value = null
  }

  async function fetchContainers(refresh?: boolean): Promise<ContainerFetchResult> {
    const version = ++listVersion
    const nodeId = getTargetNodeId()
    try {
      loading.value = true
      error.value = null
      const data = await containerApi.list(refresh, nodeId)
      if (version !== listVersion || nodeId !== getTargetNodeId()) return 'superseded'
      containers.value = data
      containersNodeId.value = nodeId
      if (!allNodes.value) currentPage.value = Math.min(currentPage.value, totalPages.value)
      return 'applied'
    } catch (e) {
      if (version !== listVersion || nodeId !== getTargetNodeId()) return 'superseded'
      error.value = e instanceof Error ? e.message : 'Failed to fetch containers'
      return 'failed'
    } finally {
      if (version === listVersion) loading.value = false
    }
  }

  async function fetchOverview() {
    const version = ++overviewVersion
    overviewLoading.value = true
    overviewFailed.value = false
    try {
      const data = await containerApi.listOverview()
      if (version !== overviewVersion) return
      overview.value = data
      if (allNodes.value) currentPage.value = Math.min(currentPage.value, totalPages.value)
    } catch {
      if (version === overviewVersion) overviewFailed.value = true
    } finally {
      if (version === overviewVersion) overviewLoading.value = false
    }
  }

  function refreshDisplayedList(refresh?: boolean) {
    return allNodes.value ? fetchOverview() : fetchContainers(refresh)
  }

  function setOverview(enabled: boolean) {
    allNodes.value = enabled
    currentPage.value = 1
  }

  /**
   * Perform action on a container
   * @param id Container ID
   * @param action Action to perform
   */
  async function performAction(id: string, action: ContainerAction, nodeId = getTargetNodeId()): Promise<boolean> {
    const key = containerRowKey(nodeId, id)
    if (busyActions.value.has(key)) return false

    busyActions.value.set(key, action)
    try {
      await containerApi.action(id, action, nodeId)
      if (allNodes.value || nodeId === getTargetNodeId()) await refreshDisplayedList()
      return true
    } finally {
      busyActions.value.delete(key)
    }
  }

  function setBatchPhase(phase: BatchPhase, action: BatchAction | null = batchAction.value): void {
    batchPhase.value = phase
    batchAction.value = phase === 'idle' ? null : action
    if (phase === 'idle') {
      batchProgress.value = { done: 0, total: 0 }
      batchNodes.value = new Set()
    }
  }

  function extractBatchError(error: unknown): {
    unauthorized?: boolean
    code?: string
    unconfirmed?: boolean
    message: string
  } {
    if (isAxiosError<{ code?: string; error?: string; message?: string }>(error)) {
      const response = error.response
      if (!response || isGatewayInterruption(response.status)) {
        return { unconfirmed: true, message: error.message || 'Network interrupted' }
      }
      if (response.status === 401) {
        return { unauthorized: true, message: 'HTTP 401' }
      }
      const code = typeof response.data?.code === 'string' ? response.data.code : undefined
      const rawMsg = response.data?.error || response.data?.message || error.message || `HTTP ${response.status}`
      if (response.status >= 500 && !response.data?.error && !response.data?.message) {
        return { unconfirmed: true, message: `HTTP ${response.status}` }
      }
      return { code, message: String(rawMsg).slice(0, 240) }
    }
    if (error instanceof Error) {
      const status = (error as { status?: number }).status
      if (status === 401) return { unauthorized: true, message: 'HTTP 401' }
      return { message: error.message.slice(0, 240) }
    }
    return { message: 'Operation failed' }
  }

  async function performBatchAction(
    action: BatchAction,
    targets: readonly BatchTarget[],
    preSkipped: readonly BatchItemResult[] = [],
  ): Promise<BatchExecutionOutcome> {
    const startAllNodes = allNodes.value
    const startNodeId = getTargetNodeId()
    const lockedTargets: BatchTarget[] = []
    const immediateSkipped: BatchItemResult[] = [...preSkipped]
    const lockedKeys = new Set<string>()
    const activeNodes = new Set<string>()

    for (const target of targets) {
      const rowBusyKey = containerRowKey(target.nodeId, target.rowId)
      if (busyActions.value.has(rowBusyKey) || lockedKeys.has(rowBusyKey) || pruningNodes.value.has(target.nodeId)) {
        immediateSkipped.push({ target, status: 'skipped', reason: 'busy' })
        continue
      }
      busyActions.value.set(rowBusyKey, action)
      lockedKeys.add(rowBusyKey)
      activeNodes.add(target.nodeId)
      lockedTargets.push(target)
    }

    batchPhase.value = 'running'
    batchAction.value = action
    batchNodes.value = activeNodes
    batchProgress.value = { done: 0, total: lockedTargets.length }

    let unauthorized = false
    const settledResults: BatchItemResult[] = [...immediateSkipped]
    let refreshFailed = false

    try {
      const workerResults = await runWithConcurrency(
        lockedTargets,
        4,
        async (target): Promise<BatchItemResult> => {
          const rowBusyKey = containerRowKey(target.nodeId, target.rowId)
          try {
            await containerApi.action(target.fullId || target.rowId, action, target.nodeId, {
              source: 'batch',
              suppressErrorMessage: true,
            })
            return { target, status: 'success' }
          } catch (error) {
            const parsed = extractBatchError(error)
            if (parsed.unauthorized) {
              if (!unauthorized) {
                unauthorized = true
                handleUnauthorized()
              }
              return { target, status: 'skipped', reason: 'unauthorized' }
            }
            if (parsed.code === 'panel_container_protected') {
              return { target, status: 'skipped', reason: 'protected' }
            }
            if (parsed.code === 'container_identity_mismatch') {
              return { target, status: 'skipped', reason: 'identityChanged' }
            }
            if (parsed.unconfirmed) {
              return { target, status: 'unconfirmed', reason: parsed.message }
            }
            return { target, status: 'failed', reason: parsed.message }
          } finally {
            busyActions.value.delete(rowBusyKey)
            lockedKeys.delete(rowBusyKey)
            batchProgress.value = {
              done: Math.min(batchProgress.value.total, batchProgress.value.done + 1),
              total: batchProgress.value.total,
            }
          }
        },
        () => unauthorized,
      )

      for (let i = 0; i < lockedTargets.length; i += 1) {
        const res = workerResults[i]
        if (res) {
          settledResults.push(res)
        } else {
          settledResults.push({
            target: lockedTargets[i]!,
            status: 'skipped',
            reason: unauthorized ? 'unauthorized' : 'unavailable',
          })
        }
      }

      if (!unauthorized && lockedTargets.length > 0) {
        const stillRelevant = allNodes.value
          ? startAllNodes || activeNodes.size > 0
          : getTargetNodeId() === startNodeId || activeNodes.has(getTargetNodeId())
        if (stillRelevant) {
          batchPhase.value = 'refreshing'
          try {
            const refreshResult = await refreshDisplayedList(true)
            if (refreshResult === 'failed' || (allNodes.value && overviewFailed.value)) {
              refreshFailed = true
            }
          } catch {
            refreshFailed = true
          }
        }
      }
    } finally {
      for (const key of lockedKeys) {
        busyActions.value.delete(key)
      }
      setBatchPhase('idle', null)
    }

    return {
      report: summarizeBatchReport(action, settledResults),
      unauthorized,
      refreshFailed,
    }
  }

  async function pruneContainers(): Promise<ContainerPruneResult | null> {
    const node = getTargetNodeId()
    if (pruningNodes.value.has(node) || batchNodes.value.has(node)) return null
    const generation = nodeGeneration
    pruningNodes.value.add(node)
    try {
      const result = await containerApi.prune()
      if (generation !== nodeGeneration) return null
      await fetchContainers(true)
      return generation === nodeGeneration ? result : null
    } finally {
      pruningNodes.value.delete(node)
    }
  }

  /**
   * Set search query
   * @param query Search string
   */
  function setSearch(query: string): void {
    searchQuery.value = query
    // Reset to first page when search changes
    currentPage.value = 1
  }

  /**
   * Set status filter
   * @param status Status to filter by
   */
  function setStatusFilter(status: ContainerState): void {
    statusFilter.value = status
    // Reset to first page when filter changes
    currentPage.value = 1
  }

  /**
   * Set sort field and toggle order if same field
   * @param field Field to sort by
   */
  function setSort(field: SortField): void {
    if (sortField.value === field) {
      // Toggle order if same field
      sortOrder.value = sortOrder.value === 'asc' ? 'desc' : 'asc'
    } else {
      sortField.value = field
      sortOrder.value = 'asc'
    }
  }

  /**
   * Set current page
   * @param page Page number
   */
  function setPage(page: number): void {
    if (page >= 1 && page <= totalPages.value) {
      currentPage.value = page
    }
  }

  /**
   * Set page size
   * @param size Number of items per page
   */
  function setPageSize(size: number): void {
    pageSize.value = size
    savePageSize(PAGE_SIZE_STORAGE_KEY, size)
    // Reset to first page when page size changes
    currentPage.value = 1
  }

  /**
   * Reset all filters and pagination
   */
  function resetFilters(): void {
    searchQuery.value = ''
    statusFilter.value = 'all'
    nodeFilter.value = imageFilter.value = null
    sortField.value = 'name'
    sortOrder.value = 'asc'
    currentPage.value = 1
  }

  return {
    // State
    containers,
    containersNodeId,
    loading,
    error,
    actionInProgress,
    batchPhase,
    batchAction,
    batchProgress,
    isBatchBusy,
    displayRows,
    searchQuery,
    statusFilter,
    sortField,
    sortOrder,
    currentPage,
    pageSize,
    allNodes,
    overviewNodes: computed(() => overview.value.nodes),
    overviewWarnings,
    overviewFailed,
    overviewImages,
    nodeFilter,
    imageFilter,
    displayLoading,
    // Getters
    filteredContainers,
    paginatedContainers,
    totalPages,
    totalContainers,
    stoppedCount,
    pruning,
    // Actions
    prepareNodeSwitch,
    fetchContainers,
    performAction,
    performBatchAction,
    setBatchPhase,
    getContainerAction,
    pruneContainers,
    setSearch,
    setStatusFilter,
    setSort,
    setPage,
    setPageSize,
    resetFilters,
    setOverview,
    refreshDisplayedList,
  }
})
