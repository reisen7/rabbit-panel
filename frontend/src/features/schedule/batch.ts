import type { TaskInput } from './types'

export interface CheckBatch {
  total: number
  finished: number
  failed: number
  createdIds: string[]
}

interface Target {
  id: string
  name: string
}

// Match the server's 80-code-point limit. Retain a distinguishing ID if the label is truncated.
function checkName(prefix: string, target: Target) {
  const name = Array.from(prefix + ' · ' + target.name)
  if (name.length <= 80) return name.join('')
  const suffix = '… · ' + target.id.slice(0, 12)
  return name.slice(0, 80 - suffix.length).join('') + suffix
}

export function buildChecks(settings: Omit<TaskInput, 'action' | 'revision' | 'containerId'>, targets: Target[]): TaskInput[] {
  return targets.map(target => ({
    ...settings,
    action: 'check',
    revision: 0,
    containerId: target.id,
    name: checkName(settings.name, target),
  }))
}
