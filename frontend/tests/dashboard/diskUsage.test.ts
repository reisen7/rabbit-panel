import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { createPinia, setActivePinia } from 'pinia'
import { flushPromises, mount } from '@vue/test-utils'
import request, { handleUnauthorized } from '@/utils/request'
import { useI18n } from '@/composables/useI18n'
import { useConfirm } from '@/composables/useConfirm'
import { useNodesStore } from '@/features/node/store'
import { getTargetNodeId, setTargetNodeId } from '@/features/node/targetNode'
import { formatBytes } from '@/utils/format'
import { diskUsageApi, type DiskUsageSummary } from '@/features/dashboard/api'
import DiskUsageCard from '@/features/dashboard/components/DiskUsageCard.vue'

const routerPush = vi.hoisted(() => vi.fn())
const toastMocks = vi.hoisted(() => ({
  success: vi.fn(),
  info: vi.fn(),
  error: vi.fn(),
}))

vi.mock('@/utils/request', () => ({
  default: { get: vi.fn(), post: vi.fn() },
  handleUnauthorized: vi.fn(),
}))
vi.mock('vue-router', () => ({ useRouter: () => ({ push: routerPush }) }))
vi.mock('@/composables/useToast', () => ({ useToast: () => toastMocks, toast: toastMocks }))

const getMock = vi.mocked(request.get)
const postMock = vi.mocked(request.post)

const sampleSummary: DiskUsageSummary = {
  images: { count: 5, activeCount: 2, totalSize: 2048, reclaimableSize: 1024 },
  containers: { count: 4, activeCount: 3, totalSize: 1024, reclaimableSize: 512 },
  volumes: { count: 3, activeCount: 2, totalSize: 4096, reclaimableSize: 2048 },
  buildCache: { count: 2, activeCount: 0, totalSize: 8192, reclaimableSize: 4096 },
  totalSize: 15360,
  reclaimableSize: 7680,
}

let pinia: ReturnType<typeof createPinia>

beforeEach(() => {
  pinia = createPinia()
  setActivePinia(pinia)
  getMock.mockReset()
  postMock.mockReset()
  routerPush.mockReset()
  toastMocks.success.mockReset()
  toastMocks.info.mockReset()
  toastMocks.error.mockReset()
  vi.mocked(handleUnauthorized).mockReset()
})

afterEach(() => {
  vi.restoreAllMocks()
  setTargetNodeId('')
  useConfirm().handleResult(false)
})

function mountCard() {
  return mount(DiskUsageCard, {
    global: { plugins: [pinia] },
  })
}

describe('diskUsageApi', () => {
  it('fetches disk usage for the target node and normalizes missing fields', async () => {
    setTargetNodeId('worker-1')
    const signal = new AbortController().signal
    getMock.mockResolvedValueOnce({
      data: {
        images: { count: 2, activeCount: 1, totalSize: 100, reclaimableSize: 25 },
      },
    })

    await expect(diskUsageApi.get(signal)).resolves.toEqual({
      images: { count: 2, activeCount: 1, totalSize: 100, reclaimableSize: 25 },
      containers: { count: 0, activeCount: 0, totalSize: 0, reclaimableSize: 0 },
      volumes: { count: 0, activeCount: 0, totalSize: 0, reclaimableSize: 0 },
      buildCache: { count: 0, activeCount: 0, totalSize: 0, reclaimableSize: 0 },
      totalSize: 0,
      reclaimableSize: 0,
    })
    expect(getMock).toHaveBeenCalledWith('/docker/disk-usage', {
      headers: { 'X-Target-Node': 'worker-1' },
      params: { _t: expect.any(Number) },
      signal,
      suppressErrorMessage: true,
    })
  })

  it('prunes build cache with an explicit timeout and normalizes the report', async () => {
    const signal = new AbortController().signal
    postMock.mockResolvedValueOnce({
      data: { cachesDeleted: ['entry-1', 'entry-2'], spaceReclaimed: 4096 },
    })

    await expect(diskUsageApi.pruneBuildCache(true, 'worker-2', signal)).resolves.toEqual({
      cachesDeleted: ['entry-1', 'entry-2'],
      spaceReclaimed: 4096,
    })
    expect(postMock).toHaveBeenCalledWith('/docker/build-cache/prune', { all: true }, {
      headers: { 'X-Target-Node': 'worker-2' },
      timeout: 65000,
      signal,
      suppressErrorMessage: true,
    })

    postMock.mockResolvedValueOnce({ data: {} })
    await expect(diskUsageApi.pruneBuildCache()).resolves.toEqual({
      cachesDeleted: [],
      spaceReclaimed: 0,
    })
    expect(postMock).toHaveBeenLastCalledWith('/docker/build-cache/prune', { all: false }, {
      headers: { 'X-Target-Node': '' },
      timeout: 65000,
      signal: undefined,
      suppressErrorMessage: true,
    })
  })

  it('handles 401 responses from both endpoints', async () => {
    const unauthorized = { isAxiosError: true, response: { status: 401 } }
    getMock.mockRejectedValueOnce(unauthorized)
    postMock.mockRejectedValueOnce(unauthorized)

    await expect(diskUsageApi.get()).rejects.toBe(unauthorized)
    await expect(diskUsageApi.pruneBuildCache()).rejects.toBe(unauthorized)
    expect(handleUnauthorized).toHaveBeenCalledTimes(2)
  })
})

describe('DiskUsageCard', () => {
  it('renders four disk categories, formatted sizes, summary badges and manage links', async () => {
    const { t } = useI18n()
    vi.spyOn(diskUsageApi, 'get').mockResolvedValue(sampleSummary)

    const wrapper = mountCard()
    await flushPromises()

    expect(wrapper.findAll('[data-testid^="disk-category-"]')).toHaveLength(4)
    expect(wrapper.text()).toContain(t('dashboard.diskUsage.images'))
    expect(wrapper.text()).toContain(t('dashboard.diskUsage.containers'))
    expect(wrapper.text()).toContain(t('dashboard.diskUsage.volumes'))
    expect(wrapper.text()).toContain(t('dashboard.diskUsage.buildCache'))
    expect(wrapper.text()).toContain(formatBytes(sampleSummary.images.totalSize))
    expect(wrapper.text()).toContain(formatBytes(sampleSummary.totalSize))
    expect(wrapper.text()).toContain(formatBytes(sampleSummary.reclaimableSize))
    expect(wrapper.text()).toContain(t('dashboard.diskUsage.activeOfTotal', { active: 2, total: 5 }))
    expect(wrapper.text()).toContain(`${t('dashboard.diskUsage.reclaimable')}: ${formatBytes(sampleSummary.images.reclaimableSize)}`)

    await wrapper.get('[data-testid="disk-manage-images"]').trigger('click')
    await wrapper.get('[data-testid="disk-manage-containers"]').trigger('click')
    await wrapper.get('[data-testid="disk-manage-volumes"]').trigger('click')
    expect(routerPush.mock.calls.map(([path]) => path)).toEqual(['/images', '/containers', '/volumes'])
  })

  it('shows an error banner and retries loading', async () => {
    const { t } = useI18n()
    const getSpy = vi.spyOn(diskUsageApi, 'get')
      .mockRejectedValueOnce(new Error('offline'))
      .mockResolvedValueOnce(sampleSummary)

    const wrapper = mountCard()
    await flushPromises()

    expect(wrapper.get('[data-testid="disk-usage-error"]').text()).toContain(t('dashboard.diskUsage.loadFailed'))
    expect(wrapper.find('[data-testid^="disk-category-"]').exists()).toBe(false)

    await wrapper.get('[data-testid="disk-usage-retry"]').trigger('click')
    await flushPromises()

    expect(getSpy).toHaveBeenCalledTimes(2)
    expect(wrapper.find('[data-testid="disk-usage-error"]').exists()).toBe(false)
    expect(wrapper.findAll('[data-testid^="disk-category-"]')).toHaveLength(4)
  })

  it('confirms before pruning build cache, toasts the result and refreshes usage', async () => {
    const { t } = useI18n()
    const { pending, handleResult } = useConfirm()
    setTargetNodeId('worker-a')
    const getSpy = vi.spyOn(diskUsageApi, 'get').mockResolvedValue(sampleSummary)
    const pruneSpy = vi.spyOn(diskUsageApi, 'pruneBuildCache')
      .mockResolvedValueOnce({ cachesDeleted: ['entry-1', 'entry-2'], spaceReclaimed: 2048 })
      .mockResolvedValueOnce({ cachesDeleted: [], spaceReclaimed: 0 })

    const wrapper = mountCard()
    await flushPromises()
    expect(getSpy).toHaveBeenCalledTimes(1)

    await wrapper.get('[data-testid="prune-build-cache"]').trigger('click')
    await flushPromises()
    expect(pending.value?.description).toBe(t('dashboard.diskUsage.pruneConfirm'))
    expect(pending.value?.destructive).toBe(true)
    expect(pruneSpy).not.toHaveBeenCalled()

    handleResult(false)
    await flushPromises()
    expect(pruneSpy).not.toHaveBeenCalled()

    await wrapper.get('[data-testid="prune-build-cache"]').trigger('click')
    await flushPromises()
    handleResult(true)
    await flushPromises()

    expect(pruneSpy).toHaveBeenCalledWith(false, 'worker-a')
    expect(toastMocks.success).toHaveBeenCalledWith(t('dashboard.diskUsage.pruneSuccess', {
      count: 2,
      size: formatBytes(2048),
    }))
    expect(getSpy).toHaveBeenCalledTimes(2)

    await wrapper.get('[data-testid="prune-all-build-cache"]').trigger('click')
    await flushPromises()
    expect(pending.value?.description).toBe(t('dashboard.diskUsage.pruneAllConfirm'))
    expect(pending.value?.destructive).toBe(true)
    handleResult(true)
    await flushPromises()

    expect(pruneSpy).toHaveBeenLastCalledWith(true, 'worker-a')
    expect(toastMocks.info).toHaveBeenCalledWith(t('dashboard.diskUsage.pruneEmpty'))
    expect(getSpy).toHaveBeenCalledTimes(3)
  })

  it('suggests pruning all cache when dangling prune reclaims nothing but cache is reclaimable and renders prominent actions', async () => {
    const { t } = useI18n()
    const { handleResult } = useConfirm()
    vi.spyOn(diskUsageApi, 'get').mockResolvedValue(sampleSummary)
    const pruneSpy = vi.spyOn(diskUsageApi, 'pruneBuildCache')
      .mockResolvedValueOnce({ cachesDeleted: [], spaceReclaimed: 0 })

    const wrapper = mountCard()
    await flushPromises()

    const danglingButton = wrapper.get('[data-testid="prune-build-cache"]')
    const allButton = wrapper.get('[data-testid="prune-all-build-cache"]')
    expect(danglingButton.classes()).toEqual(expect.arrayContaining([
      'bg-amber-500/15', 'text-amber-700', 'dark:text-amber-300', 'border-amber-500/40',
    ]))
    expect(allButton.classes()).toEqual(expect.arrayContaining([
      'bg-destructive/15', 'text-destructive', 'border-destructive/50',
    ]))
    expect(danglingButton.find('svg').exists()).toBe(true)
    expect(allButton.find('svg').exists()).toBe(true)

    await danglingButton.trigger('click')
    await flushPromises()
    handleResult(true)
    await flushPromises()

    expect(pruneSpy).toHaveBeenCalledWith(false, '')
    expect(toastMocks.info).toHaveBeenCalledWith(t('dashboard.diskUsage.pruneEmptyUseAll', {
      size: formatBytes(sampleSummary.buildCache.reclaimableSize),
    }))
    expect(toastMocks.info).not.toHaveBeenCalledWith(t('dashboard.diskUsage.pruneEmpty'))
  })

  it('aborts pruning without calling the API when the node changes while confirming', async () => {
    const { pending, handleResult } = useConfirm()
    setTargetNodeId('worker-a')
    vi.spyOn(diskUsageApi, 'get').mockResolvedValue(sampleSummary)
    const pruneSpy = vi.spyOn(diskUsageApi, 'pruneBuildCache')

    const wrapper = mountCard()
    await flushPromises()

    await wrapper.get('[data-testid="prune-build-cache"]').trigger('click')
    await flushPromises()
    expect(pending.value).toBeTruthy()
    setTargetNodeId('worker-b')
    handleResult(true)
    await flushPromises()

    expect(pruneSpy).not.toHaveBeenCalled()
    expect(toastMocks.success).not.toHaveBeenCalled()
    expect(toastMocks.error).not.toHaveBeenCalled()
  })

  it('ignores stale responses from the previous node after switching nodes', async () => {
    let resolveMain!: (value: DiskUsageSummary) => void
    let resolveEdge!: (value: DiskUsageSummary) => void
    const mainSummary: DiskUsageSummary = {
      ...sampleSummary,
      images: { ...sampleSummary.images, totalSize: 3072 },
      totalSize: 3072,
    }
    const edgeSummary: DiskUsageSummary = {
      ...sampleSummary,
      images: { ...sampleSummary.images, totalSize: 1024 * 1024 },
      totalSize: 1024 * 1024,
    }
    const getSpy = vi.spyOn(diskUsageApi, 'get')
      .mockImplementationOnce(() => new Promise((resolve) => { resolveMain = resolve }))
      .mockImplementationOnce(() => new Promise((resolve) => { resolveEdge = resolve }))

    const nodesStore = useNodesStore(pinia)
    const baseNode = {
      id: 'main', mode: 'master', name: 'main', address: 'local', status: 'online',
      cpu: 0, memory: 0, disk: 0, containers: 0, last_seen: '', labels: {},
    } as const
    nodesStore.nodes = [baseNode, { ...baseNode, id: 'edge', mode: 'worker', name: 'edge' }]
    nodesStore.setCurrentNode('main')

    const wrapper = mountCard()
    await flushPromises()
    expect(getSpy).toHaveBeenCalledTimes(1)
    const firstSignal = getSpy.mock.calls[0]?.[0]
    expect(firstSignal?.aborted).toBe(false)

    nodesStore.setCurrentNode('edge')
    await flushPromises()
    expect(getSpy).toHaveBeenCalledTimes(2)
    expect(firstSignal?.aborted).toBe(true)
    expect(getTargetNodeId()).toBe('edge')

    resolveEdge(edgeSummary)
    await flushPromises()
    expect(wrapper.get('[data-testid="disk-usage-total"]').text()).toContain(formatBytes(edgeSummary.totalSize))

    resolveMain(mainSummary)
    await flushPromises()
    expect(wrapper.get('[data-testid="disk-usage-total"]').text()).toContain(formatBytes(edgeSummary.totalSize))
    expect(wrapper.get('[data-testid="disk-usage-total"]').text()).not.toContain(formatBytes(mainSummary.totalSize))
    expect(wrapper.text()).toContain(formatBytes(edgeSummary.images.totalSize))
    expect(wrapper.text()).not.toContain(formatBytes(mainSummary.images.totalSize))
  })
})
