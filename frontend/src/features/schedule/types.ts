export const operations = ['start', 'restart', 'stop'] as const
export type Action = 'check' | typeof operations[number]
export type RunStatus = 'running' | 'success' | 'failed' | 'skipped' | 'interrupted'

export interface Timing {
  cron: string
  timezone: string
}

export interface TaskInput extends Timing {
  name: string
  containerId: string
  action: Action
  enabled: boolean
  revision: number
}

export interface Task extends TaskInput {
  id: number
  containerName: string
  nextAt: number
  lastAt: number
  lastStatus: RunStatus | ''
}

export interface Run {
  id: number
  trigger: 'manual' | 'scheduled'
  containerName: string
  action: Action
  status: RunStatus
  startedAt: number
  finishedAt: number
  message: string
}
