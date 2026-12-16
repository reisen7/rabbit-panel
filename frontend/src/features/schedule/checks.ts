import type { Task } from './types'

// Count each inspection once, using its latest result rather than counting individual runs.
export function summarizeChecks(checks: Pick<Task, 'lastAt' | 'lastStatus'>[], now: Date) {
  const counts = { success: 0, failed: 0, running: 0, pending: 0 }
  for (const check of checks) {
    if (check.lastStatus === 'running') counts.running++
    else if (!check.lastAt || new Date(check.lastAt * 1000).toDateString() !== now.toDateString()) counts.pending++
    else if (check.lastStatus === 'success') counts.success++
    else if (check.lastStatus === 'failed' || check.lastStatus === 'interrupted') counts.failed++
    else counts.pending++
  }
  return counts
}
