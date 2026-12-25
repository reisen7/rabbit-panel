import { afterEach, describe, expect, it, vi } from 'vitest'
import { createPinia, setActivePinia } from 'pinia'
import { AxiosError, AxiosHeaders } from 'axios'
import { useContainerStore } from '@/features/container/store'
import { containerApi } from '@/features/container/api'
import { containerRowKey } from '@/features/container/overview'
import type { BatchTarget } from '@/features/container/batch'

const handleUnauthorized = vi.hoisted(() => vi.fn())
vi.mock('@/utils/request', async (importOriginal) => {
  const original = await importOriginal<typeof import('@/utils/request')>()
  return { ...original, handleUnauthorized }
})

function makeTarget(nodeId: string, rowId: string, fullId = `${rowId}full0000000000000000`): BatchTarget {
  return {
    key: containerRowKey(nodeId, rowId),
    rowId,
    fullId,
    name: `svc-${rowId}`,
    nodeId,
    nodeName: nodeId || 'master',
    state: 'running',
  }
}

function axiosError(status: number, data?: Record<string, unknown>) {
  return new AxiosError(
    `Request failed with status ${status}`,
    'ERR_BAD_REQUEST',
    undefined,
    undefined,
    {
      status,
      statusText: '',
      headers: {},
      config: { headers: new AxiosHeaders() },
      data,
    },
  )
}

afterEach(() => {
  vi.restoreAllMocks()
  vi.clearAllMocks()
})

describe('useContainerStore batch actions', () => {
  it('caps concurrency at 4, sends verified fullId + source=batch, and refreshes once', async () => {
    setActivePinia(createPinia())
    const store = useContainerStore()
    let active = 0
    let peak = 0

    const actionSpy = vi.spyOn(containerApi, 'action').mockImplementation(async () => {
      active += 1
      peak = Math.max(peak, active)
      await new Promise((resolve) => setTimeout(resolve, 5))
      active -= 1
    })
    const listSpy = vi.spyOn(containerApi, 'list').mockResolvedValue([])

    const targets = Array.from({ length: 12 }, (_, i) => makeTarget('', `c${i}`))
    const outcome = await store.performBatchAction('restart', targets)

    expect(peak).toBeLessThanOrEqual(4)
    expect(peak).toBeGreaterThan(1)
    expect(outcome.report.succeeded).toBe(12)
    expect(outcome.report.failed).toBe(0)
    expect(outcome.refreshFailed).toBe(false)
    expect(listSpy).toHaveBeenCalledTimes(1)
    expect(actionSpy.mock.calls[0]).toEqual([
      targets[0]!.fullId,
      'restart',
      '',
      { source: 'batch', suppressErrorMessage: true },
    ])
    expect(store.batchPhase).toBe('idle')
    expect(store.actionInProgress).toBe(false)
  })

  it('tracks partial failures, protected panel skips, and unconfirmed network drops without aborting peers', async () => {
    setActivePinia(createPinia())
    const store = useContainerStore()

    vi.spyOn(containerApi, 'action').mockImplementation(async (id) => {
      if (id.startsWith('panel')) throw axiosError(409, { code: 'panel_container_protected', error: 'Panel protected' })
      if (id.startsWith('bad')) throw axiosError(500, { error: 'Port already allocated' })
      if (id.startsWith('net')) throw new AxiosError('Network Error', 'ERR_NETWORK')
    })
    vi.spyOn(containerApi, 'list').mockRejectedValue(new Error('refresh boom'))

    const targets = [
      makeTarget('', 'ok1'),
      makeTarget('', 'panel1'),
      makeTarget('worker-1', 'bad1'),
      makeTarget('worker-2', 'net1'),
    ]
    const outcome = await store.performBatchAction('stop', targets)

    expect(outcome.report.succeeded).toBe(1)
    expect(outcome.report.skipped).toBe(1)
    expect(outcome.report.failed).toBe(1)
    expect(outcome.report.unconfirmed).toBe(1)
    expect(outcome.report.succeededKeys).toEqual([targets[0]!.key])
    expect(outcome.report.failedKeys).toEqual([targets[2]!.key])
    expect(outcome.report.unconfirmedKeys).toEqual([targets[3]!.key])
    expect(outcome.refreshFailed).toBe(true)
    expect(store.batchPhase).toBe('idle')
  })

  it('stops dispatching new targets on 401 and calls handleUnauthorized once', async () => {
    setActivePinia(createPinia())
    const store = useContainerStore()

    const actionSpy = vi.spyOn(containerApi, 'action').mockRejectedValue(axiosError(401, { error: 'unauthorized' }))
    const listSpy = vi.spyOn(containerApi, 'list').mockResolvedValue([])

    const targets = Array.from({ length: 10 }, (_, i) => makeTarget('', `u${i}`))
    const outcome = await store.performBatchAction('start', targets)

    expect(outcome.unauthorized).toBe(true)
    expect(handleUnauthorized).toHaveBeenCalledTimes(1)
    expect(actionSpy.mock.calls.length).toBeLessThanOrEqual(4)
    expect(listSpy).not.toHaveBeenCalled()
    expect(outcome.report.skipped).toBe(10)
    expect(store.batchPhase).toBe('idle')
  })

  it('skips rows already locked by a single-row action and keeps row-level busy key aligned with short rowId', async () => {
    setActivePinia(createPinia())
    const store = useContainerStore()
    let finishSingle!: () => void

    vi.spyOn(containerApi, 'action')
      .mockImplementationOnce(() => new Promise((resolve) => { finishSingle = resolve }))
      .mockResolvedValueOnce()
    vi.spyOn(containerApi, 'list').mockResolvedValue([])

    const singlePromise = store.performAction('busy1', 'restart', '')
    expect(store.getContainerAction('busy1', '')).toBe('restart')

    const outcome = await store.performBatchAction('stop', [
      makeTarget('', 'busy1'),
      makeTarget('', 'free2'),
    ])

    expect(outcome.report.succeeded).toBe(1)
    expect(outcome.report.skipped).toBe(1)
    expect(outcome.report.results.find((r) => r.target.rowId === 'busy1')).toMatchObject({
      status: 'skipped',
      reason: 'busy',
    })

    finishSingle()
    await singlePromise
    expect(store.actionInProgress).toBe(false)
  })
})
