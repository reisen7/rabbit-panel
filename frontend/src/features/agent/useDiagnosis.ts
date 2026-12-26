import { useI18n } from '@/composables/useI18n'
import { useToast } from '@/composables/useToast'
import { useAgentStore } from './store'
import { useFloatWindowsStore } from '@/layouts/floatWindows'
import { containerApi } from '@/features/container/api'
import { nodesApi } from '@/features/node/api'
import { handleUnauthorized } from '@/utils/request'
import { isAbortError } from '@/utils/sse'
import {
  checkAgentConfig,
  isUnauthorizedError,
  streamDiagnosis,
  type AgentConfigCheckResult,
} from './api'
import {
  buildDiagnosisPrompt,
  redactDiagnosticText,
  selectDiagnosticLogs,
  summarizeAlert,
  summarizeContainer,
  type DiagnosisContext,
  type DiagnosisTarget,
  type SafeAlertSummary,
  type SafeContainerSummary,
} from './diagnosis'
import type { ContainerConfig } from '@/features/container/types'
import type { NotifyAlertRecord } from '@/features/notify/api'

const PREPARE_TIMEOUT_MS = 5000
let activeRunSequence = 0

interface TimeoutSignal {
  signal: AbortSignal
  timedOut: () => boolean
  abort: () => void
  dispose: () => void
}

function createTimeoutSignal(parent: AbortSignal, timeoutMs: number): TimeoutSignal {
  const controller = new AbortController()
  let timedOut = false
  const timer = setTimeout(() => {
    if (!controller.signal.aborted) {
      timedOut = true
      controller.abort()
    }
  }, timeoutMs)
  const onParentAbort = () => {
    if (!controller.signal.aborted) controller.abort()
  }
  if (parent.aborted) controller.abort()
  else parent.addEventListener('abort', onParentAbort, { once: true })
  return {
    signal: controller.signal,
    timedOut: () => timedOut,
    abort: () => {
      if (!controller.signal.aborted) controller.abort()
    },
    dispose: () => {
      clearTimeout(timer)
      parent.removeEventListener('abort', onParentAbort)
    },
  }
}

async function withSignalFallback<T>(promise: Promise<T>, signal: AbortSignal, fallback: T): Promise<T> {
  if (signal.aborted) return fallback
  return await new Promise<T>((resolve, reject) => {
    let settled = false
    const onAbort = () => {
      if (settled) return
      settled = true
      signal.removeEventListener('abort', onAbort)
      resolve(fallback)
    }
    signal.addEventListener('abort', onAbort, { once: true })
    promise.then(
      (value) => {
        if (settled) return
        settled = true
        signal.removeEventListener('abort', onAbort)
        resolve(value)
      },
      (error) => {
        if (settled) return
        settled = true
        signal.removeEventListener('abort', onAbort)
        reject(error)
      },
    )
  })
}

function sliceText(text: string, max: number): string {
  return Array.from(text).slice(0, max).join('')
}

function redactedTargetLabel(target: DiagnosisTarget): string {
  const node = target.nodeName || target.nodeId || 'master'
  const container = target.containerName || target.containerId || '-'
  return redactDiagnosticText(`${node} / ${container}`)
}

interface PreparedDiagnosis {
  language: 'zh-CN' | 'en-US'
  context: DiagnosisContext
  targetLabel: string
  summary: string
}

interface PrepareContext {
  signal: AbortSignal
  isCurrentRun: () => boolean
  addNotice: (notice: string) => void
}

export interface ComposeFailureDiagnosisInput {
  projectName: string
  action: string
  output: string
  nodeId?: string
  nodeName?: string
}

export function useDiagnosis() {
  const { t, language } = useI18n()
  const toast = useToast()
  const agentStore = useAgentStore()
  const floatWindows = useFloatWindowsStore()

  let activeController: AbortController | null = null

  const currentLanguage = (): 'zh-CN' | 'en-US' =>
    language.value === 'en-US' ? 'en-US' : 'zh-CN'

  const mapDiagnosisError = (error: unknown): string => {
    const raw = error instanceof Error ? error.message : String(error ?? '')
    const trimmed = raw.trim()
    if (!trimmed) return t('agent.diagnosisFailed')
    if (trimmed === 'agent is disabled') return t('agent.disabledHint')
    if (trimmed === 'agent config is incomplete') return t('agent.incompleteHint')
    if (trimmed === 'diagnosis message contains unredacted credentials') {
      return t('agent.diagnosisRedactionFailed')
    }
    if (trimmed === 'request cancelled') return t('agent.diagnosisCancelled')
    if (trimmed === 'request timed out') return t('agent.diagnosisFailed')
    if (trimmed === 'diagnosis stream incomplete' || trimmed === 'empty diagnosis response') {
      return t('agent.diagnosisFailed')
    }
    return sliceText(redactDiagnosticText(trimmed), 500)
  }

  const buildSummary = (
    target: DiagnosisTarget,
    evidence: { container?: SafeContainerSummary; alert?: SafeAlertSummary; logCount?: number },
  ): string => {
    const parts: string[] = []
    if (evidence.alert) {
      parts.push(`${evidence.alert.title}: ${sliceText(evidence.alert.content, 300)}`)
    }
    if (evidence.container) {
      parts.push(`image=${evidence.container.image}, state=${evidence.container.state}`)
    }
    if (evidence.logCount) {
      parts.push(t('agent.diagnosisLogLines', { count: evidence.logCount }))
    }
    const raw = parts.join('\n') || redactedTargetLabel(target)
    return sliceText(redactDiagnosticText(raw), 800)
  }

  const executeDiagnosis = async (
    initialTargetLabel: string,
    prepare: (ctx: PrepareContext) => Promise<PreparedDiagnosis | null>,
  ): Promise<void> => {
    if (!agentStore.tryAcquire('preparingDiagnosis')) {
      toast.warning(t('agent.busy'))
      return
    }

    const controller = new AbortController()
    const runId = ++activeRunSequence
    activeController = controller
    const { signal } = controller
    agentStore.diagnosisRunId = runId
    agentStore.registerDiagnosisCancel(() => controller.abort())

    const isCurrentRun = () => activeRunSequence === runId && agentStore.diagnosisRunId === runId

    const openPreparingPanel = () => {
      if (!isCurrentRun()) return
      floatWindows.active = 'agent'
      agentStore.diagnosisOpen = true
      agentStore.diagnosisTitle = t('agent.diagnosisTitle')
      agentStore.diagnosisTargetLabel = initialTargetLabel
      agentStore.diagnosisSummary = ''
      agentStore.diagnosisReply = ''
      agentStore.diagnosisStatus = 'preparing'
      agentStore.diagnosisError = ''
      agentStore.diagnosisNotices = []
      agentStore.diagnosisNeedsSettings = false
    }

    const closeCurrentDiagnosis = () => {
      if (!isCurrentRun()) return
      agentStore.closeDiagnosis()
    }

    openPreparingPanel()

    try {
      const configTimeout = createTimeoutSignal(signal, PREPARE_TIMEOUT_MS)
      let config: AgentConfigCheckResult = { status: 'error', unauthorized: false }
      let configError: unknown
      try {
        config = await withSignalFallback(
          checkAgentConfig({ signal: configTimeout.signal }),
          configTimeout.signal,
          { status: 'error', unauthorized: false },
        )
      } catch (error) {
        if (!configTimeout.timedOut() && !signal.aborted) configError = error
      } finally {
        configTimeout.dispose()
      }
      const configTimedOut = configTimeout.timedOut()
      if (signal.aborted || !isCurrentRun()) return
      if (configTimedOut) {
        if (!signal.aborted) toast.error(t('agent.diagnosisStatusFailed'))
        closeCurrentDiagnosis()
        return
      }
      if (configError) throw configError
      if (config.unauthorized) {
        closeCurrentDiagnosis()
        return
      }
      if (config.status === 'error') {
        closeCurrentDiagnosis()
        toast.error(t('agent.diagnosisStatusFailed'))
        return
      }
      if (config.status === 'disabled' || config.status === 'incomplete') {
        const hint =
          config.status === 'disabled' ? t('agent.disabledHint') : t('agent.incompleteHint')
        if (!isCurrentRun()) return
        floatWindows.active = 'agent'
        agentStore.diagnosisOpen = true
        agentStore.diagnosisTitle = t('agent.diagnosisTitle')
        agentStore.diagnosisTargetLabel = initialTargetLabel
        agentStore.diagnosisSummary = ''
        agentStore.diagnosisReply = ''
        agentStore.diagnosisStatus = 'error'
        agentStore.diagnosisError = hint
        agentStore.diagnosisNotices = [hint]
        agentStore.diagnosisNeedsSettings = true
        toast.warning(hint)
        return
      }

      const addNotice = (notice: string) => {
        if (!isCurrentRun() || !agentStore.diagnosisOpen) return
        if (!agentStore.diagnosisNotices.includes(notice)) {
          agentStore.diagnosisNotices.push(notice)
        }
      }

      const prepared = await prepare({ signal, isCurrentRun, addNotice })
      if (!isCurrentRun() || !prepared || signal.aborted) return
      agentStore.diagnosisTargetLabel = prepared.targetLabel
      agentStore.diagnosisSummary = prepared.summary
      const message = buildDiagnosisPrompt(prepared.context, prepared.language)

      if (!agentStore.transitionActivity('preparingDiagnosis', 'diagnosing')) {
        if (isCurrentRun() && agentStore.diagnosisOpen && agentStore.diagnosisStatus === 'preparing') {
          agentStore.diagnosisStatus = 'cancelled'
        }
        return
      }

      if (!isCurrentRun()) return
      agentStore.diagnosisStatus = 'streaming'
      agentStore.diagnosisReply = ''

      try {
        await streamDiagnosis(
          { message, node_id: prepared.context.target.nodeId },
          {
            signal: controller.signal,
            onChunk: (text) => {
              if (
                isCurrentRun() &&
                !controller.signal.aborted &&
                agentStore.diagnosisOpen &&
                agentStore.activity === 'diagnosing'
              ) {
                agentStore.diagnosisReply += text
              }
            },
          },
        )
        if (!isCurrentRun()) return
        if (controller.signal.aborted) {
          if (agentStore.diagnosisOpen && agentStore.diagnosisStatus === 'streaming') {
            agentStore.diagnosisStatus = 'cancelled'
          }
        } else if (agentStore.diagnosisOpen) {
          agentStore.diagnosisStatus = 'done'
        }
      } catch (error) {
        if (!isCurrentRun()) return
        if (isAbortError(error) || controller.signal.aborted) {
          if (agentStore.diagnosisOpen && agentStore.diagnosisStatus === 'streaming') {
            agentStore.diagnosisStatus = 'cancelled'
          }
        } else if (agentStore.diagnosisOpen) {
          agentStore.diagnosisStatus = 'error'
          agentStore.diagnosisError = mapDiagnosisError(error)
        }
      }
    } catch (error) {
      if (!isCurrentRun()) return
      if (isAbortError(error) || signal.aborted) {
        if (
          agentStore.diagnosisOpen &&
          (agentStore.diagnosisStatus === 'preparing' || agentStore.diagnosisStatus === 'streaming')
        ) {
          agentStore.diagnosisStatus = 'cancelled'
        }
      } else if (!agentStore.diagnosisOpen) {
        toast.error(t('agent.diagnosisStatusFailed'))
      } else if (agentStore.diagnosisStatus !== 'streaming') {
        agentStore.diagnosisStatus = 'error'
        agentStore.diagnosisError = mapDiagnosisError(error)
      }
    } finally {
      if (activeRunSequence === runId && activeController === controller) {
        activeController = null
      }
      if (isCurrentRun()) {
        if (signal.aborted && agentStore.diagnosisOpen && agentStore.diagnosisStatus === 'preparing') {
          agentStore.diagnosisStatus = 'cancelled'
        }
        agentStore.registerDiagnosisCancel(null)
        if (agentStore.activity === 'preparingDiagnosis' || agentStore.activity === 'diagnosing') {
          agentStore.release()
        }
      }
    }
  }

  const diagnoseLogs = async (
    target: DiagnosisTarget,
    lines: readonly string[],
  ): Promise<void> => {
    const frozenTarget: DiagnosisTarget = { ...target }
    const frozenLines = [...lines]
    const targetLabel = redactedTargetLabel(frozenTarget)

    await executeDiagnosis(targetLabel, async ({ signal, isCurrentRun, addNotice }) => {
      let containerSummary: SafeContainerSummary | undefined
      const notices: string[] = []
      const recordNotice = (notice: string) => {
        notices.push(notice)
        addNotice(notice)
      }

      if (frozenTarget.containerId) {
        const timeout = createTimeoutSignal(signal, PREPARE_TIMEOUT_MS)
        try {
          const config: ContainerConfig = await containerApi.inspect(
            frozenTarget.containerId,
            frozenTarget.nodeId,
            {
              signal: timeout.signal,
              timeout: PREPARE_TIMEOUT_MS,
              suppressErrorMessage: true,
            },
          )
          if (signal.aborted) return null
          containerSummary = summarizeContainer(config)
        } catch (error) {
          if (signal.aborted) return null
          if (isUnauthorizedError(error)) {
            handleUnauthorized()
            if (isCurrentRun()) agentStore.closeDiagnosis()
            return null
          }
          recordNotice(t('agent.diagnosisInspectUnavailable'))
        } finally {
          timeout.dispose()
        }
      }

      const selectedLogs = selectDiagnosticLogs(frozenLines)
      if (selectedLogs.length === 0) {
        recordNotice(t('agent.diagnosisNoLogs'))
      }

      const context: DiagnosisContext = {
        target: frozenTarget,
        container: containerSummary,
        logs: selectedLogs,
        notices,
      }
      return {
        language: currentLanguage(),
        context,
        targetLabel,
        summary: buildSummary(frozenTarget, {
          container: containerSummary,
          logCount: selectedLogs.length,
        }),
      }
    })
  }

  const diagnoseAlert = async (record: NotifyAlertRecord): Promise<void> => {
    // Freeze the alert snapshot immediately so parent list changes cannot alter the diagnosis.
    const frozenRecord: NotifyAlertRecord = { ...record }
    const initialTarget: DiagnosisTarget = {
      nodeId: frozenRecord.node_id || '',
      nodeName: frozenRecord.node_name,
      containerId: frozenRecord.container_id || '',
      containerName: frozenRecord.container_name || '',
    }
    const initialLabel = redactedTargetLabel(initialTarget)

    await executeDiagnosis(initialLabel, async ({ signal, isCurrentRun, addNotice }) => {
      const notices: string[] = []
      const recordNotice = (notice: string) => {
        notices.push(notice)
        addNotice(notice)
      }

      let nodeId = String(frozenRecord.node_id ?? '').trim()
      if (nodeId.toLowerCase() === 'master') nodeId = ''
      if (nodeId) {
        const nodeTimeout = createTimeoutSignal(signal, PREPARE_TIMEOUT_MS)
        try {
          // Let Axios settle cancellation; racing a fallback would discard a concurrent 401.
          const nodes = await nodesApi.list({ signal: nodeTimeout.signal })
          if (nodes.some((node) => node.mode === 'master' && node.id === nodeId)) nodeId = ''
        } catch (error) {
          if (isUnauthorizedError(error)) {
            handleUnauthorized()
            if (isCurrentRun()) agentStore.closeDiagnosis()
            return null
          }
          // Offline nodes and timed-out lookups retain the alert's original target.
        } finally {
          nodeTimeout.dispose()
        }
      }
      if (signal.aborted || !isCurrentRun()) return null

      const targetKey = frozenRecord.container_id || frozenRecord.container_name || ''
      let containerSummary: SafeContainerSummary | undefined
      let alertLogs: string[] = []

      if (targetKey) {
        const fetchTimeout = createTimeoutSignal(signal, PREPARE_TIMEOUT_MS)
        const lines: string[] = []
        try {
          const inspectPromise = containerApi.inspect(targetKey, nodeId, {
            signal: fetchTimeout.signal,
            timeout: PREPARE_TIMEOUT_MS,
            suppressErrorMessage: true,
          })
          const logsPromise = containerApi.streamLogs(targetKey, {
            follow: false,
            tail: 100,
            timestamps: true,
            nodeId,
            signal: fetchTimeout.signal,
            onOpen: () => {},
            onLine: (line) => {
              if (!fetchTimeout.signal.aborted && !signal.aborted) lines.push(line)
            },
          })

          // A 401 stops both requests immediately; other failures only omit that evidence.
          const missingEvidence = (error: unknown) => {
            if (isUnauthorizedError(error)) throw error
            return null
          }
          const [config, logs] = await Promise.all([
            inspectPromise.catch(missingEvidence),
            logsPromise.catch(missingEvidence),
          ])
          if (signal.aborted) return null
          if (config) containerSummary = summarizeContainer(config)
          else recordNotice(t('agent.diagnosisInspectUnavailable'))

          if (logs === null) {
            recordNotice(t('agent.diagnosisLogsUnavailable'))
          } else if (lines.length === 0) {
            recordNotice(t('agent.diagnosisNoLogs'))
          } else {
            alertLogs = lines
          }
        } catch (error) {
          if (!isUnauthorizedError(error)) throw error
          fetchTimeout.abort()
          const handled = error && typeof error === 'object' && 'handled' in error && error.handled === true
          if (!handled) handleUnauthorized()
          if (isCurrentRun()) agentStore.closeDiagnosis()
          return null
        } finally {
          fetchTimeout.dispose()
        }
      } else {
        recordNotice(t('agent.diagnosisInspectUnavailable'))
        recordNotice(t('agent.diagnosisLogsUnavailable'))
      }
      if (signal.aborted || !isCurrentRun()) return null

      const alertSummary = summarizeAlert(frozenRecord)
      const target: DiagnosisTarget = {
        nodeId,
        nodeName: frozenRecord.node_name,
        containerId: frozenRecord.container_id || '',
        containerName: frozenRecord.container_name || '',
      }
      const selectedLogs = selectDiagnosticLogs(alertLogs)
      const context: DiagnosisContext = {
        target,
        container: containerSummary,
        alert: alertSummary,
        logs: selectedLogs,
        notices,
      }
      return {
        language: currentLanguage(),
        context,
        targetLabel: redactedTargetLabel(target),
        summary: buildSummary(target, {
          container: containerSummary,
          alert: alertSummary,
          logCount: selectedLogs.length,
        }),
      }
    })
  }

  const diagnoseComposeFailure = async (input: ComposeFailureDiagnosisInput): Promise<void> => {
    const frozenTarget: DiagnosisTarget = {
      nodeId: input.nodeId ?? '',
      nodeName: input.nodeName,
      containerId: '',
      containerName: `compose:${input.projectName}`,
    }
    const frozenAction = input.action
    const frozenOutput = input.output
    const targetLabel = redactedTargetLabel(frozenTarget)

    await executeDiagnosis(targetLabel, async ({ addNotice }) => {
      const notices: string[] = []
      const recordNotice = (notice: string) => {
        notices.push(notice)
        addNotice(notice)
      }

      const actionNotice = `Compose action: ${redactDiagnosticText(frozenAction || 'action')}`
      recordNotice(actionNotice)
      const selectedLogs = selectDiagnosticLogs(redactDiagnosticText(frozenOutput).split('\n'))
      if (selectedLogs.length === 0) {
        recordNotice(t('agent.diagnosisNoLogs'))
      }

      const context: DiagnosisContext = {
        target: frozenTarget,
        logs: selectedLogs,
        notices,
      }
      return {
        language: currentLanguage(),
        context,
        targetLabel,
        summary: buildSummary(frozenTarget, { logCount: selectedLogs.length }),
      }
    })
  }

  const cancelPreparation = () => {
    if (agentStore.activity === 'preparingDiagnosis') {
      activeController?.abort()
    }
  }

  return {
    diagnoseLogs,
    diagnoseAlert,
    diagnoseComposeFailure,
    cancelPreparation,
  }
}
