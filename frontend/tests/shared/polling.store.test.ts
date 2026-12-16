import { describe, it, expect, vi, beforeEach, afterEach } from 'vitest'
import { setActivePinia, createPinia } from 'pinia'
import { useSystemStore } from '@/features/dashboard/store'
import { useNodesStore } from '@/features/node/store'
import { systemApi } from '@/features/dashboard/api'
import { nodesApi } from '@/features/node/api'

describe('Store polling ref-counting (F2)', () => {
  beforeEach(() => {
    vi.useFakeTimers()
    setActivePinia(createPinia())
  })

  afterEach(() => {
    vi.restoreAllMocks()
    vi.useRealTimers()
  })

  it('keeps system polling alive after Dashboard unmounts while SystemMonitor remains mounted', async () => {
    const statsSpy = vi.spyOn(systemApi, 'stats').mockResolvedValue({
      cpu: 10,
      memory: 20,
      memoryUsed: 1,
      memoryTotal: 5,
      disk: 30,
      diskUsed: 3,
      diskTotal: 10,
      time: '12:00:00',
    })

    const store = useSystemStore()

    // SystemMonitor mounts + Dashboard mounts
    store.startPolling()
    await Promise.resolve()
    store.startPolling()
    await Promise.resolve()

    // Dashboard unmounts (only 1 of 2 subscribers stops)
    store.stopPolling()
    const callsAfterDashboardUnmount = statsSpy.mock.calls.length

    await vi.advanceTimersByTimeAsync(5000)
    expect(statsSpy.mock.calls.length).toBeGreaterThan(callsAfterDashboardUnmount)

    // SystemMonitor unmounts (last subscriber stops)
    store.stopPolling()
    const callsAfterAllStop = statsSpy.mock.calls.length

    await vi.advanceTimersByTimeAsync(10000)
    expect(statsSpy.mock.calls.length).toBe(callsAfterAllStop)
  })

  it('keeps nodes polling alive until last subscriber stops and force-stops on worker 404', async () => {
    const listSpy = vi.spyOn(nodesApi, 'list').mockResolvedValue([])
    const store = useNodesStore()

    store.startPolling()
    await Promise.resolve()
    store.startPolling()
    await Promise.resolve()

    store.stopPolling()
    const callsAfterOneStop = listSpy.mock.calls.length
    await vi.advanceTimersByTimeAsync(5000)
    expect(listSpy.mock.calls.length).toBeGreaterThan(callsAfterOneStop)

    // Worker 404 should force-stop polling regardless of subscriber count
    listSpy.mockRejectedValueOnce({ response: { status: 404 } })
    await vi.advanceTimersByTimeAsync(5000)
    const callsAfter404 = listSpy.mock.calls.length
    await vi.advanceTimersByTimeAsync(15000)
    expect(listSpy.mock.calls.length).toBe(callsAfter404)
  })
})
