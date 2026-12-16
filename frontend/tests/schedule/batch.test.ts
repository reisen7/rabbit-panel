import { expect, it } from 'vitest'
import { buildChecks } from '@/features/schedule/batch'

it('distinguishes truncated check names without splitting Unicode characters', () => {
  const checks = buildChecks({ name: '🐇'.repeat(75), cron: '5 * * * *', timezone: 'UTC', enabled: false }, [
    { id: 'aaaaaaaaaaaa', name: 'worker-1' }, { id: 'bbbbbbbbbbbb', name: 'worker-2' },
  ])
  for (const task of checks) {
    expect(Array.from(task.name)).toHaveLength(80)
    expect(task.name.endsWith(task.containerId)).toBe(true)
    expect(task).toMatchObject({ enabled: false, action: 'check', revision: 0, cron: '5 * * * *', timezone: 'UTC' })
  }
  expect(checks[0]!.name).not.toBe(checks[1]!.name)
})
