import { expect, it } from 'vitest'
import { summarizeChecks } from '@/features/schedule/checks'

it('summarizes the latest check per task across the local midnight boundary', () => {
  const midnight = new Date(2026, 11, 17).getTime() / 1000
  expect(summarizeChecks([
    { lastAt: midnight - 1, lastStatus: 'failed' },
    { lastAt: midnight, lastStatus: 'success' },
    { lastAt: midnight, lastStatus: 'interrupted' },
    { lastAt: midnight, lastStatus: 'failed' },
    { lastAt: midnight, lastStatus: 'skipped' },
    { lastAt: 0, lastStatus: '' },
    { lastAt: midnight - 1, lastStatus: 'running' },
  ], new Date(2026, 11, 17, 9))).toEqual({ success: 1, failed: 2, pending: 3, running: 1 })
})
