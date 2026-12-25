import { describe, it, expect } from 'vitest'
import {
  isActionEligible,
  runWithConcurrency,
  summarizeBatchReport,
  summarizeTargetNodes,
  type BatchAction,
  type BatchItemResult,
  type BatchTarget,
} from '@/features/container/batch'

const target = (overrides: Partial<BatchTarget> = {}): BatchTarget => ({
  key: 'node-1:abc',
  rowId: 'abc',
  fullId: 'abc123def456',
  name: 'web',
  nodeId: 'node-1',
  nodeName: 'node-1',
  state: 'running',
  ...overrides,
})

describe('isActionEligible', () => {
  const actions: BatchAction[] = ['start', 'stop', 'restart', 'remove']

  it('returns correct eligibility for every state and action', () => {
    const matrix: Record<string, Record<BatchAction, boolean>> = {
      running: { start: false, stop: true, restart: true, remove: true },
      exited: { start: true, stop: false, restart: false, remove: true },
      created: { start: true, stop: false, restart: false, remove: true },
      dead: { start: false, stop: false, restart: false, remove: true },
      paused: { start: false, stop: false, restart: false, remove: false },
      restarting: { start: false, stop: false, restart: false, remove: false },
      removing: { start: false, stop: false, restart: false, remove: false },
      unknown: { start: false, stop: false, restart: false, remove: false },
    }
    for (const [state, expected] of Object.entries(matrix)) {
      for (const action of actions) {
        expect(isActionEligible(state, action), `${state} / ${action}`).toBe(expected[action])
      }
    }
  })
})

describe('runWithConcurrency', () => {
  it('bounds active workers to the limit and preserves result order', async () => {
    const items = Array.from({ length: 60 }, (_, index) => index)
    let active = 0
    let peak = 0
    const results = await runWithConcurrency(items, 4, async (item) => {
      active += 1
      peak = Math.max(peak, active)
      await new Promise(resolve => setTimeout(resolve, (item % 5) + 1))
      active -= 1
      return item * 2
    })
    expect(peak).toBeLessThanOrEqual(4)
    expect(peak).toBeGreaterThan(1)
    expect(results).toEqual(items.map(item => item * 2))
  })

  it('stops dispatching new items when shouldStop becomes true', async () => {
    const items = [0, 1, 2, 3, 4, 5, 6, 7, 8, 9]
    const started: number[] = []
    let unauthorized = false
    const results = await runWithConcurrency(
      items,
      2,
      async (item) => {
        started.push(item)
        if (item === 3) unauthorized = true
        await new Promise(resolve => setTimeout(resolve, 1))
        return item
      },
      () => unauthorized,
    )
    expect(started).toEqual([0, 1, 2, 3])
    expect(results.slice(0, 4)).toEqual([0, 1, 2, 3])
    expect(results.slice(4)).toEqual(items.slice(4).map(() => undefined))
  })

  it('clamps limits below one and handles empty inputs', async () => {
    const one = await runWithConcurrency([5, 6], 0, async item => item + 1)
    expect(one).toEqual([6, 7])
    expect(await runWithConcurrency([], 4, async () => 1)).toEqual([])
  })
})

describe('summarizeTargetNodes', () => {
  it('groups targets by node preserving first-appearance order with unique names', () => {
    const summaries = summarizeTargetNodes([
      { nodeId: 'node-1', nodeName: 'alpha' },
      { nodeId: 'node-2', nodeName: 'beta' },
      { nodeId: 'node-1', nodeName: 'alpha' },
    ])
    expect(summaries).toEqual([
      { nodeId: 'node-1', nodeName: 'alpha', displayName: 'alpha', count: 2 },
      { nodeId: 'node-2', nodeName: 'beta', displayName: 'beta', count: 1 },
    ])
  })

  it('disambiguates duplicate node names with node id or master fallback', () => {
    const summaries = summarizeTargetNodes([
      { nodeId: '', nodeName: 'shared' },
      { nodeId: 'worker-1', nodeName: 'shared' },
      { nodeId: 'other', nodeName: 'unique' },
    ])
    expect(summaries).toEqual([
      { nodeId: '', nodeName: 'shared', displayName: 'shared (master)', count: 1 },
      { nodeId: 'worker-1', nodeName: 'shared', displayName: 'shared (worker-1)', count: 1 },
      { nodeId: 'other', nodeName: 'unique', displayName: 'unique', count: 1 },
    ])
  })
})

describe('summarizeBatchReport', () => {
  it('counts statuses and fills key buckets', () => {
    const results: BatchItemResult[] = [
      { target: target({ key: 'a' }), status: 'success' },
      { target: target({ key: 'b' }), status: 'failed', reason: 'boom' },
      { target: target({ key: 'c' }), status: 'skipped', reason: 'protected' },
      { target: target({ key: 'd' }), status: 'unconfirmed', reason: 'timeout' },
      { target: target({ key: 'e' }), status: 'success' },
      { target: target({ key: 'f' }), status: 'failed', reason: 'again' },
      { target: target({ key: 'g' }), status: 'skipped', reason: 'busy' },
    ]
    const report = summarizeBatchReport('remove', results)
    expect(report.action).toBe('remove')
    expect(report.total).toBe(7)
    expect(report.succeeded).toBe(2)
    expect(report.failed).toBe(2)
    expect(report.skipped).toBe(2)
    expect(report.unconfirmed).toBe(1)
    expect(report.succeededKeys).toEqual(['a', 'e'])
    expect(report.failedKeys).toEqual(['b', 'f'])
    expect(report.unconfirmedKeys).toEqual(['d'])
    expect(report.results).toEqual(results)
  })

  it('handles empty result lists', () => {
    expect(summarizeBatchReport('start', [])).toEqual({
      action: 'start',
      total: 0,
      succeeded: 0,
      failed: 0,
      skipped: 0,
      unconfirmed: 0,
      results: [],
      failedKeys: [],
      succeededKeys: [],
      unconfirmedKeys: [],
    })
  })
})
