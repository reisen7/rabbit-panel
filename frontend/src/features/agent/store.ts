import { computed, ref } from 'vue'
import { defineStore } from 'pinia'

export type AgentActivity = 'idle' | 'chat' | 'preparingDiagnosis' | 'diagnosing'
export type DiagnosisStatus = 'idle' | 'preparing' | 'streaming' | 'done' | 'error' | 'cancelled'

export interface AgentMessage {
  role: 'user' | 'assistant'
  content: string
}

/**
 * Global coordination store for the AI assistant.
 * It arbitrates the single active AI operation (chat or diagnosis) across the
 * chat page and floating windows, and keeps transient diagnosis display state.
 * It never stores raw logs or raw container configurations.
 */
export const useAgentStore = defineStore('agent', () => {
  const activity = ref<AgentActivity>('idle')
  const diagnosisOpen = ref(false)
  const diagnosisTitle = ref('')
  const diagnosisTargetLabel = ref('')
  const diagnosisSummary = ref('')
  const diagnosisReply = ref('')
  const diagnosisStatus = ref<DiagnosisStatus>('idle')
  const diagnosisError = ref('')
  const diagnosisNotices = ref<string[]>([])
  const diagnosisNeedsSettings = ref(false)
  const diagnosisRunId = ref(0)
  // Chat history is shared across the Agent page and floating window so clearing
  // one view immediately updates the other and stale history cannot be resent.
  const messages = ref<AgentMessage[]>([])
  const historyLoaded = ref(false)
  const historyVersion = ref(0)
  const sessionVersion = ref(0)

  let diagnosisCancel: (() => void) | null = null

  const isBusy = computed(() => activity.value !== 'idle')
  const isChatBusy = computed(() => activity.value === 'chat')
  const isDiagnosing = computed(
    () => activity.value === 'preparingDiagnosis' || activity.value === 'diagnosing',
  )
  const isDiagnosisActive = computed(
    () => diagnosisStatus.value === 'preparing' || diagnosisStatus.value === 'streaming',
  )

  function tryAcquire(next: Exclude<AgentActivity, 'idle'>): boolean {
    if (activity.value !== 'idle') return false
    activity.value = next
    return true
  }

  function transitionActivity(from: AgentActivity, to: AgentActivity): boolean {
    if (activity.value !== from) return false
    activity.value = to
    return true
  }

  function release(expected?: AgentActivity): void {
    if (expected && activity.value !== expected) return
    activity.value = 'idle'
  }

  function registerDiagnosisCancel(fn: (() => void) | null): void {
    diagnosisCancel = fn
  }

  function cancelDiagnosis(): void {
    diagnosisCancel?.()
    if (diagnosisStatus.value === 'preparing' || diagnosisStatus.value === 'streaming') {
      diagnosisStatus.value = 'cancelled'
    }
  }

  function clearDiagnosisState(): void {
    diagnosisTitle.value = ''
    diagnosisTargetLabel.value = ''
    diagnosisSummary.value = ''
    diagnosisReply.value = ''
    diagnosisStatus.value = 'idle'
    diagnosisError.value = ''
    diagnosisNotices.value = []
    diagnosisNeedsSettings.value = false
    diagnosisRunId.value = 0
  }

  function setMessages(next: readonly AgentMessage[]): void {
    messages.value = next.map((message) => ({ role: message.role, content: message.content }))
    historyVersion.value++
  }

  function appendMessage(message: AgentMessage): void {
    messages.value.push({ role: message.role, content: message.content })
    historyVersion.value++
  }

  function updateMessage(index: number, message: AgentMessage): void {
    if (index < 0 || index >= messages.value.length) return
    messages.value.splice(index, 1, { role: message.role, content: message.content })
    historyVersion.value++
  }

  function clearMessages(): void {
    messages.value = []
    historyLoaded.value = false
    historyVersion.value++
  }

  function invalidateHistory(): void {
    historyVersion.value++
  }

  function closeDiagnosis(): void {
    if (
      diagnosisStatus.value === 'preparing' ||
      diagnosisStatus.value === 'streaming' ||
      activity.value === 'preparingDiagnosis' ||
      activity.value === 'diagnosing'
    ) {
      cancelDiagnosis()
      if (activity.value === 'preparingDiagnosis' || activity.value === 'diagnosing') {
        release()
      }
    }
    diagnosisCancel = null
    diagnosisOpen.value = false
    clearDiagnosisState()
  }

  function resetSession(): void {
    sessionVersion.value++
    closeDiagnosis()
    clearMessages()
    release()
  }

  return {
    activity,
    diagnosisOpen,
    diagnosisTitle,
    diagnosisTargetLabel,
    diagnosisSummary,
    diagnosisReply,
    diagnosisStatus,
    diagnosisError,
    diagnosisNotices,
    diagnosisNeedsSettings,
    diagnosisRunId,
    messages,
    historyLoaded,
    historyVersion,
    sessionVersion,
    resetSession,
    isBusy,
    isChatBusy,
    isDiagnosing,
    isDiagnosisActive,
    tryAcquire,
    transitionActivity,
    release,
    setMessages,
    appendMessage,
    updateMessage,
    clearMessages,
    invalidateHistory,
    registerDiagnosisCancel,
    cancelDiagnosis,
    closeDiagnosis,
    clearDiagnosisState,
  }
})
