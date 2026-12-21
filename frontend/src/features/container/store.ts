import { defineStore } from 'pinia'
import { getTargetNodeId } from '@/features/node/targetNode'
import { ref, computed } from 'vue'
import { containerApi } from './api'
import type { ContainerInfo, ContainerOverview, ContainerPruneResult } from './types'
import { containerRowKey, filterContainerRows, overviewRows } from './overview'
import { getSavedPageSize, savePageSize } from '@/utils/pagination'

export type ContainerAction = 'start' | 'stop' | 'restart' | 'remove'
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

  async function pruneContainers(): Promise<ContainerPruneResult | null> {
    const node = getTargetNodeId()
    if (pruningNodes.value.has(node)) return null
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
