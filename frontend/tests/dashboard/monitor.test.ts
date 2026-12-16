import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { createPinia, disposePinia, setActivePinia } from 'pinia'
import { flushPromises, mount } from '@vue/test-utils'
import request, { handleUnauthorized } from '@/utils/request'
import { useSystemStore } from '@/features/dashboard/store'
import { useNodesStore } from '@/features/node/store'
import { setTargetNodeId } from '@/features/node/targetNode'
import SystemMonitor from '@/features/dashboard/components/SystemMonitor.vue'

vi.mock('@/utils/request', () => ({ default: { get: vi.fn() }, handleUnauthorized: vi.fn() }))

const sample = (cpu: number) => ({
  data: { cpu, memory: 20, memory_used: 2, memory_total: 10, disk: 50, disk_used: 4, disk_total: 8, time: '12:30:15' },
})
const get = vi.mocked(request.get)
let pinia: ReturnType<typeof createPinia>

beforeEach(() => {
  pinia = createPinia()
  setActivePinia(pinia)
})

afterEach(() => {
  useSystemStore().stopPolling(true)
  disposePinia(pinia)
  setTargetNodeId('')
  vi.resetAllMocks()
})

describe('node-specific system statistics', () => {
  it('refreshes the header without Dashboard, including fallback from an offline worker', async () => {
    const nodes = useNodesStore()
    const master = {
      id: 'main', mode: 'master', name: 'main', address: 'local', status: 'online',
      cpu: 0, memory: 0, disk: 0, containers: 0, last_seen: '', labels: {},
    } as const
    nodes.nodes = [master, { ...master, mode: 'worker', id: 'edge' }]
    nodes.setCurrentNode('main')
    get.mockResolvedValueOnce(sample(12)).mockResolvedValueOnce(sample(87))
    const wrapper = mount(SystemMonitor)
    try {
      await flushPromises()
      expect(wrapper.text()).toContain('12.0%')
      nodes.setCurrentNode('edge')
      await flushPromises()
      expect(get).toHaveBeenNthCalledWith(2, '/system/stats', expect.objectContaining({
        headers: { 'X-Target-Node': 'edge' }, params: { _t: expect.any(Number) },
      }))
      expect(wrapper.text()).toContain('87.0%')
      expect(useSystemStore().stats.memoryUsed).toBe(2)
      get.mockResolvedValueOnce({ data: [master] }).mockResolvedValueOnce(sample(13))
      await nodes.fetchNodes()
      await flushPromises()
      expect(get).toHaveBeenLastCalledWith('/system/stats', expect.objectContaining({ headers: {} }))
      expect(wrapper.text()).toContain('13.0%')
      expect(useSystemStore().history.map(point => point.cpu)).toEqual([13])
    } finally {
      wrapper.unmount()
    }
  })

  it('clears history immediately and a late response cannot overwrite a newer visit to the same node', async () => {
    let resolveOld!: (value: ReturnType<typeof sample>) => void
    get.mockResolvedValueOnce(sample(7))
      .mockImplementationOnce(() => new Promise(resolve => { resolveOld = resolve }))
      .mockResolvedValueOnce(sample(41))
      .mockResolvedValueOnce(sample(9))
    const store = useSystemStore()
    store.startPolling()
    await store.fetchStats()
    const slow = store.fetchStats()
    setTargetNodeId('edge')
    expect(store.stats.time).toBe('')
    expect(store.history).toEqual([])
    await store.fetchStats()
    expect(store.stats.cpu).toBe(41)
    setTargetNodeId('')
    await store.fetchStats()
    resolveOld(sample(99))
    await slow
    expect(store.stats.cpu).toBe(9)
    expect(store.history.map(point => point.cpu)).toEqual([9])
    expect(get).toHaveBeenCalledTimes(4)
  })

  it('ignores late failures without clearing the new request or triggering a login prompt', async () => {
    let rejectOld!: (reason: unknown) => void
    let resolveNew!: (value: ReturnType<typeof sample>) => void
    get.mockImplementationOnce(() => new Promise((_, reject) => { rejectOld = reject }))
      .mockImplementationOnce(() => new Promise(resolve => { resolveNew = resolve }))
    const store = useSystemStore()
    store.startPolling()
    setTargetNodeId('edge')
    rejectOld({ isAxiosError: true, response: { status: 401 } })
    await flushPromises()
    expect(store.loading).toBe(true)
    expect(store.error).toBeNull()
    expect(handleUnauthorized).not.toHaveBeenCalled()
    resolveNew(sample(0))
    await flushPromises()
    expect(store.stats.cpu).toBe(0)
    expect(store.hasStats).toBe(true)
  })

  it('keeps the last 20 real samples and never plots a failed poll as a new reading', async () => {
    const store = useSystemStore()
    for (let cpu = 0; cpu <= 20; cpu++) {
      get.mockResolvedValueOnce(sample(cpu))
      await store.fetchStats()
    }
    get.mockRejectedValueOnce(new Error('offline'))
    await store.fetchStats()
    expect(store.error).toBe('offline')
    expect(store.history).toHaveLength(20)
    expect(store.history[0].cpu).toBe(1)
    expect(store.stats.cpu).toBe(20)
    setTargetNodeId('edge')
    expect(store.hasStats).toBe(false)
    expect(get).toHaveBeenCalledTimes(22)
  })

  it('handles a current 401 once and never plots a malformed response as zero', async () => {
    const store = useSystemStore()
    get.mockRejectedValueOnce({ isAxiosError: true, response: { status: 401 } })
      .mockResolvedValueOnce({ data: '<html>proxy error</html>' })
    await store.fetchStats()
    expect(handleUnauthorized).toHaveBeenCalledOnce()
    await store.fetchStats()
    expect(store.hasStats).toBe(false)
    expect(store.error).toBeTruthy()
  })
})

it('marks old readings until a retry succeeds and distinguishes a missing first sample', async () => {
  get.mockRejectedValueOnce(new Error('offline')).mockResolvedValueOnce(sample(37))
    .mockRejectedValueOnce(new Error('offline'))
  const wrapper = mount(SystemMonitor)
  const store = useSystemStore()
  try {
    await flushPromises()
    expect(wrapper.get('[role="status"]').text()).not.toContain('12:30:15')
    await store.fetchStats()
    await flushPromises()
    expect(wrapper.find('[role="status"]').exists()).toBe(false)
    await store.fetchStats()
    await flushPromises()
    expect(wrapper.text()).toContain('37.0%')
    expect(wrapper.get('[role="status"]').text()).toContain('12:30:15')
    get.mockResolvedValueOnce(sample(21))
    const retry = store.fetchStats()
    expect(store.error).toBeTruthy()
    await retry
    await flushPromises()
    expect(wrapper.find('[role="status"]').exists()).toBe(false)
    expect(wrapper.text()).toContain('21.0%')
  } finally {
    wrapper.unmount()
  }
})

it('aborts a pending request only when the last subscriber leaves', async () => {
  get.mockImplementationOnce(() => new Promise(() => {}))
  const store = useSystemStore()
  store.startPolling()
  store.startPolling()
  const signal = get.mock.calls[0][1]?.signal
  store.stopPolling()
  expect(signal?.aborted).toBe(false)
  store.stopPolling()
  expect(signal?.aborted).toBe(true)
})
