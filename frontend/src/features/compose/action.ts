import { handleUnauthorized } from '@/utils/request'
import { getTargetNodeId } from '@/features/node/targetNode'
import { isGatewayInterruption } from '@/utils/gateway'
import { consumeSSEStream, isAbortError } from '@/utils/sse'
import { composeApi, type ComposeActionStatus } from './api'

export type ComposeAction = 'up' | 'down' | 'restart' | 'pull'
export type ActionResult = 'success' | 'failed' | 'unknown'

export interface ComposeActionOptions {
  pollIntervalMs?: number
  maxDisconnectedWaitMs?: number
  maxRecoveryWaitMs?: number
  startedAt?: number
  targetNode?: string
  syncOutput?: (output: string) => void
  onReconnecting?: () => void
}

const DEFAULT_POLL_INTERVAL_MS = 1500
const DEFAULT_MAX_DISCONNECTED_WAIT_MS = 20_000
const DEFAULT_MAX_RECOVERY_WAIT_MS = 10 * 60_000
const TASK_START_TOLERANCE_MS = 60_000

function errorHttpStatus(error: unknown): number | undefined {
  if (typeof error !== 'object' || error === null) return undefined
  const candidate = error as { response?: { status?: unknown }; status?: unknown }
  const status = candidate.response?.status ?? candidate.status
  return typeof status === 'number' ? status : undefined
}

function errorDetailFromText(text: string): string {
  const trimmed = text.trim()
  if (!trimmed) return ''
  if (trimmed.startsWith('{')) {
    try {
      const parsed = JSON.parse(trimmed) as { error?: unknown; message?: unknown }
      if (typeof parsed.error === 'string' && parsed.error.trim()) return parsed.error.trim()
      if (typeof parsed.message === 'string' && parsed.message.trim()) return parsed.message.trim()
    } catch {
      // Plain text or malformed JSON falls back to the raw response body.
    }
  }
  return trimmed
}

async function readResponseDetail(response: Response): Promise<string> {
  try {
    return errorDetailFromText(await response.text())
  } catch {
    return ''
  }
}

function splitOutputLines(output: string): string[] {
  if (!output) return []
  return (output.endsWith('\n') ? output.slice(0, -1) : output).split('\n')
}

function matchesActionState(
  state: ComposeActionStatus,
  taskId: string | undefined,
  project: string,
  action: ComposeAction,
  startedAt: number,
): boolean {
  if (state.project && state.project !== project) return false
  if (taskId) return state.task_id === taskId
  if (state.action !== action) return false
  const started = typeof state.started_at === 'string' ? Date.parse(state.started_at) : NaN
  if (!Number.isFinite(started)) return false
  return started >= startedAt - TASK_START_TOLERANCE_MS
}

function waitForPoll(ms: number, signal: AbortSignal): Promise<boolean> {
  if (signal.aborted) return Promise.resolve(false)
  return new Promise((resolve) => {
    let settled = false
    let timer: ReturnType<typeof setTimeout> | undefined
    const finish = (completed: boolean) => {
      if (settled) return
      settled = true
      if (timer !== undefined) clearTimeout(timer)
      signal.removeEventListener('abort', onAbort)
      resolve(completed)
    }
    const onAbort = () => finish(false)
    timer = setTimeout(() => finish(true), ms)
    signal.addEventListener('abort', onAbort, { once: true })
  })
}

export async function runComposeAction(
  project: string,
  action: ComposeAction,
  signal: AbortSignal,
  append: (line: string) => void,
  options: ComposeActionOptions = {},
): Promise<ActionResult | null> {
  const targetNode = options.targetNode ?? getTargetNodeId()
  const startedAt = options.startedAt ?? Date.now()
  let taskId: string | undefined
  let observedOutput = ''
  let observedLines: string[] = []

  const appendLine = (line: string) => {
    observedLines.push(line)
    observedOutput += line + '\n'
    append(line)
  }
  const applyServerOutput = (output: string) => {
    if (!output) return
    observedOutput = output
    const serverLines = splitOutputLines(output)
    if (options.syncOutput) {
      observedLines = serverLines
      options.syncOutput(output)
      return
    }
    if (serverLines.length > observedLines.length) {
      for (let index = observedLines.length; index < serverLines.length; index++) {
        const line = serverLines[index] ?? ''
        observedLines.push(line)
        append(line)
      }
      return
    }
    observedLines = serverLines
  }

  const recover = async (): Promise<ActionResult | null> => {
    const pollIntervalMs = options.pollIntervalMs ?? DEFAULT_POLL_INTERVAL_MS
    const maxDisconnectedWaitMs = options.maxDisconnectedWaitMs ?? DEFAULT_MAX_DISCONNECTED_WAIT_MS
    const maxRecoveryWaitMs = options.maxRecoveryWaitMs ?? DEFAULT_MAX_RECOVERY_WAIT_MS
    const recoveryStartedAt = Date.now()
    let attempted = false
    let connected = false
    let reconnectNotified = false

    while (true) {
      if (signal.aborted) return null
      if (attempted) {
        const elapsed = Date.now() - recoveryStartedAt
        if (elapsed >= maxRecoveryWaitMs) return 'unknown'
        if (!connected && elapsed >= maxDisconnectedWaitMs) return 'unknown'
      }
      attempted = true

      let state: ComposeActionStatus
      try {
        state = await composeApi.actionStatus(project, targetNode, signal)
      } catch (error) {
        if (signal.aborted || isAbortError(error)) return null
        const status = errorHttpStatus(error)
        if (status === 401) {
          handleUnauthorized()
          return null
        }
        if (status === 404) return 'unknown'
        if (status !== undefined && !isGatewayInterruption(status)) return 'unknown'
        if (Date.now() - recoveryStartedAt >= maxRecoveryWaitMs) return 'unknown'
        if (!connected && Date.now() - recoveryStartedAt >= maxDisconnectedWaitMs) return 'unknown'
        if (!reconnectNotified) {
          reconnectNotified = true
          options.onReconnecting?.()
        }
        if (!(await waitForPoll(pollIntervalMs, signal))) return null
        continue
      }
      if (signal.aborted) return null
      if (!state || !matchesActionState(state, taskId, project, action, startedAt)) return 'unknown'

      connected = true
      if (state.output) applyServerOutput(state.output)
      if (state.status === 'running') {
        if (Date.now() - recoveryStartedAt >= maxRecoveryWaitMs) return 'unknown'
        if (!(await waitForPoll(pollIntervalMs, signal))) return null
        continue
      }
      if (state.status === 'success') return 'success'
      if (state.status === 'failed') {
        if (state.error && !observedOutput.includes(state.error)) appendLine(state.error)
        return 'failed'
      }
      return 'unknown'
    }
  }

  try {
    const headers: Record<string, string> = { 'Content-Type': 'application/json' }
    if (targetNode) headers['X-Target-Node'] = targetNode
    const response = await fetch('/api/compose/action', {
      method: 'POST',
      headers,
      body: JSON.stringify({ project, action }),
      signal,
    })
    if (signal.aborted) return null
    if (response.status === 401) {
      handleUnauthorized()
      return null
    }
    if (response.status === 409) {
      const detail = await readResponseDetail(response)
      if (signal.aborted) return null
      appendLine(detail || '该项目正在执行 Compose 操作，请等待当前任务完成')
      return 'failed'
    }
    if (isGatewayInterruption(response.status)) return await recover()
    if (!response.ok) {
      const detail = await readResponseDetail(response)
      if (signal.aborted) return null
      if (response.status >= 500 && (!detail || detail.startsWith('<'))) return await recover()
      appendLine(detail || 'HTTP ' + response.status)
      return 'failed'
    }

    taskId = response.headers.get('x-compose-task-id')?.trim() || undefined
    if (!response.body) return await recover()

    // HTTP 200 only opens the stream. EOF before an explicit result is inconclusive.
    let result: ActionResult = 'unknown'
    await consumeSSEStream(response.body, ({ event, data }, stop) => {
      if (event === 'task') {
        const id = data.trim()
        if (id) taskId = id
      } else if (event === 'log') {
        appendLine(data)
      } else if (event === 'error') {
        appendLine(data)
        result = 'failed'
        stop()
      } else if (event === 'done') {
        if (data === 'success' || data === 'failed') result = data
        stop()
      }
    }, signal)
    if (signal.aborted) return null
    if (result === 'unknown') return await recover()
    return result
  } catch (error) {
    if (signal.aborted || isAbortError(error)) return null
    return await recover()
  }
}
