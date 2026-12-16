import { expect, it, vi } from 'vitest'
import { createPinia, disposePinia, setActivePinia } from 'pinia'
import { mount } from '@vue/test-utils'
import { nextTick } from 'vue'
import Dashboard from '@/features/dashboard/Dashboard.vue'
import { useSystemStore } from '@/features/dashboard/store'
import { systemApi } from '@/features/dashboard/api'
import { setTargetNodeId } from '@/features/node/targetNode'
import type { SystemStats } from '@/features/dashboard/types'

const charts = vi.hoisted(() => ({
  init: vi.fn(() => ({ setOption: vi.fn(), clear: vi.fn(), dispose: vi.fn(), resize: vi.fn() })),
  graphic: { LinearGradient: class {} },
}))
vi.mock('@/features/dashboard/charts', () => charts)
vi.mock('@/features/update/components/UpdateBanner.vue', () => ({ default: { template: '<div />' } }))
vi.mock('@/features/update/components/UpdateDialog.vue', () => ({ default: { template: '<div />' } }))
vi.mock('@/features/dashboard/components/NodeTopologyCard.vue', () => ({ default: { template: '<div />' } }))
vi.mock('@/features/container/api', () => ({ containerApi: { list: async () => [] } }))
vi.mock('@/composables/useTheme', async () => {
  const { ref } = await import('vue')
  return { useTheme: () => ({ theme: ref('light') }) }
})

it('plots only real readings with server time, clearing charts while the new worker loads', async () => {
  vi.useFakeTimers()
  const pinia = createPinia()
  setActivePinia(pinia)
  const sample: SystemStats = {
    cpu: 32, memory: 15, memoryUsed: 15, memoryTotal: 100,
    disk: 90, diskUsed: 90, diskTotal: 100, time: '2026-12-17 12:34:56',
  }
  let finish!: (sample: SystemStats) => void
  vi.spyOn(systemApi, 'stats').mockResolvedValueOnce(sample)
    .mockImplementationOnce(() => new Promise(resolve => { finish = resolve }))
  const wrapper = mount(Dashboard)
  try {
    await vi.advanceTimersByTimeAsync(110)
    const [line, , gauge] = charts.init.mock.results.map(call => call.value)
    expect(line.setOption.mock.lastCall[0].series[0].data).toEqual([32])
    expect(line.setOption.mock.lastCall[0].xAxis.data).toEqual(['12:34:56'])
    setTargetNodeId('worker')
    await nextTick()
    expect(wrapper.text()).not.toContain('32.0%')
    expect(line.setOption.mock.lastCall[0].series[0].data).toEqual([])
    expect(gauge.clear).toHaveBeenCalled()
    finish({ ...sample, cpu: 67, disk: 44 })
    await useSystemStore().fetchStats()
    await nextTick()
    expect(line.setOption.mock.lastCall[0].series[0].data).toEqual([67])
    expect(gauge.setOption.mock.lastCall[0].series[0].data[0].value).toBe(44)
  } finally {
    wrapper.unmount()
    disposePinia(pinia)
    setTargetNodeId('')
    vi.restoreAllMocks()
    vi.useRealTimers()
  }
})
