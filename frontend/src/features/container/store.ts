import { defineStore } from 'pinia'
import { getTargetNodeId } from '@/features/node/targetNode'
import { ref, computed } from 'vue'
import { containerApi } from './api'
import type { ContainerInfo, ContainerPruneResult } from './types'
import { getSavedPageSize, savePageSize } from '@/utils/pagination'

export type ContainerAction = 'start' | 'stop' | 'restart' | 'remove'
export type ContainerState = 'all' | 'running' | 'exited' | 'paused' | 'created' | 'dead'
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

  function actionKey(nodeId: string, containerId: string): string {
    return JSON.stringify([nodeId, containerId])
  }

  function getContainerAction(containerId: string): ContainerAction | undefined {
    return busyActions.value.get(actionKey(getTargetNodeId(), containerId))
  }
  
  // Search and filter state
  const searchQuery = ref('')
  const statusFilter = ref<ContainerState>('all')
  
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
    let result = [...containers.value]

    // Filter by search query (name or image)
    if (searchQuery.value) {
      const query = searchQuery.value.toLowerCase()
      result = result.filter(
        (c) =>
          c.name.toLowerCase().includes(query) ||
          c.image.toLowerCase().includes(query)
      )
    }

    // Filter by status
    if (statusFilter.value !== 'all') {
      result = result.filter((c) => c.state === statusFilter.value)
    }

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
  let nodeGeneration = 0

  function prepareNodeSwitch(): void {
    nodeGeneration++
    listVersion++
    loading.value = false
    containersNodeId.value = null
    containers.value = []
    currentPage.value = 1
    error.value = null
  }

  async function fetchContainers(refresh?: boolean): Promise<void> {
    const version = ++listVersion
    const nodeId = getTargetNodeId()
    try {
      loading.value = true
      error.value = null
      const data = await containerApi.list(refresh, nodeId)
      if (version === listVersion && nodeId === getTargetNodeId()) {
        containers.value = data
        containersNodeId.value = nodeId
      }
    } catch (e) {
      if (version !== listVersion) return
      error.value = e instanceof Error ? e.message : 'Failed to fetch containers'
    } finally {
      if (version === listVersion) loading.value = false
    }
  }

  /**
   * Perform action on a container
   * @param id Container ID
   * @param action Action to perform
   */
  async function performAction(id: string, action: ContainerAction): Promise<boolean> {
    const nodeId = getTargetNodeId()
    const key = actionKey(nodeId, id)
    if (busyActions.value.has(key)) return false

    busyActions.value.set(key, action)
    try {
      await containerApi.action(id, action, nodeId)
      if (nodeId === getTargetNodeId()) await fetchContainers()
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
  }
})
