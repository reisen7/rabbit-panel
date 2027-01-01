import { ref, getCurrentInstance, onUnmounted, watch } from 'vue'
import { storeToRefs } from 'pinia'
import { useI18n } from '@/composables/useI18n'
import { useToast } from '@/composables/useToast'
import { handleUnauthorized } from '@/utils/request'
import { getTargetNodeId } from '@/features/node/targetNode'
import { isAbortError } from '@/utils/sse'
import { checkAgentConfig, consumeAgentStream } from './api'
import { renderDiagnosisMarkdown } from './diagnosis'
import { useAgentStore } from './store'

export type { AgentMessage } from './store'

export type ConfirmState = 'pending' | 'approved' | 'done' | 'rejected' | 'expired'

export interface ConfirmRequest {
  id: string
  command: string
  summary: string
  state: ConfirmState
}

export type AgentStatus = 'ready' | 'disabled' | 'incomplete' | 'error'

export const AGENT_CONFIG_UPDATED_EVENT = 'rabbit:agent-config-updated'

// useAgentChat 封装 AI 对话的完整客户端逻辑：
// 结构化 SSE 事件解析（文本片段/确认请求/错误）、危险操作确认回执、历史记录加载。
// AgentChat 页面与浮动聊天窗共用，避免协议解析出现两份实现。
export function useAgentChat(scrollToBottom: () => void) {
  const { t } = useI18n()
  const toast = useToast()
  const agentStore = useAgentStore()
  const { messages, historyLoaded } = storeToRefs(agentStore)

  // isThinking 在整个流式响应期间为 true（输入锁定），
  // 避免用户在等待确认的暂停间隙再次发送消息。
  const isThinking = ref(false)
  // waitingReply 仅控制"思考中"气泡：收到首个内容（文本或确认请求）后消失。
  const waitingReply = ref(false)
  const confirmations = ref<ConfirmRequest[]>([])
  const agentStatus = ref<AgentStatus>('ready')
  let activeStreamController: AbortController | null = null
  let clearingHistory = false
  let historyLoadSeq = 0

  // 显式返回状态：网络失败必须是 error，不能残留为 ready。
  const checkConfig = async (): Promise<AgentStatus> => {
    try {
      const result = await checkAgentConfig()
      agentStatus.value = result.status
      return result.status
    } catch {
      agentStatus.value = 'error'
      return 'error'
    }
  }

  const refreshAgentStatus = checkConfig

  const mapFriendlyError = (raw: string): string => {
    const trimmed = raw.trim()
    if (trimmed === 'agent is disabled') {
      agentStatus.value = 'disabled'
      return t('agent.disabledHint')
    }
    if (trimmed === 'agent config is incomplete') {
      agentStatus.value = 'incomplete'
      return t('agent.incompleteHint')
    }
    return trimmed
  }

  const abortChat = () => {
    if (activeStreamController) {
      activeStreamController.abort()
      activeStreamController = null
    }
  }

  // Reset both the page and floating chat before any queued stream callback runs.
  watch(() => agentStore.sessionVersion, () => {
    abortChat()
    clearingHistory = false
    isThinking.value = false
    waitingReply.value = false
    confirmations.value = []
  }, { flush: 'sync' })

  const handleConfigUpdated = () => {
    void refreshAgentStatus()
  }

  if (getCurrentInstance()) {
    if (typeof window !== 'undefined') {
      window.addEventListener(AGENT_CONFIG_UPDATED_EVENT, handleConfigUpdated)
    }
    onUnmounted(() => {
      abortChat()
      if (typeof window !== 'undefined') {
        window.removeEventListener(AGENT_CONFIG_UPDATED_EVENT, handleConfigUpdated)
      }
    })
  }

  const renderMarkdown = (text: string) => {
    if (!text) return ''
    const formattedText = text
      .replace(/\[\[TOOL:\s*(.*?)\]\]/g, '> 🛠️ **正在执行工具**: `$1`')
      .replace(/\$\$TOOL_CALL:\s*(.*?)\$\$/g, '> ⚙️ *$1*')
      .replace(/\$\$/g, '')
    // Apply the same resource-free allowlist to chat history and diagnosis.
    return renderDiagnosisMarkdown(formattedText)
  }

  const loadHistory = async () => {
    if (clearingHistory || isThinking.value || activeStreamController || agentStore.isChatBusy) return
    const requestId = ++historyLoadSeq
    const version = agentStore.historyVersion
    const session = agentStore.sessionVersion
    try {
      const response = await fetch('/api/agent/history')
      if (session !== agentStore.sessionVersion) return
      if (response.status === 401) {
        handleUnauthorized()
        return
      }
      if (response.ok) {
        const data = await response.json()
        // Late history responses must never overwrite an active, cleared or newly started conversation.
        if (requestId !== historyLoadSeq || version !== agentStore.historyVersion) return
        if (activeStreamController || isThinking.value || agentStore.isChatBusy) return
        if (Array.isArray(data)) {
          agentStore.setMessages(data.map((m: { role: string; content: string }) => ({
            role: m.role as 'user' | 'assistant',
            content: m.content,
          })))
          historyLoaded.value = true
          scrollToBottom()
        }
      }
    } catch (e) {
      console.error('Failed to load history:', e)
    }
  }

  const clearHistory = async () => {
    if (!agentStore.tryAcquire('chat')) {
      toast.warning(t('agent.busy'))
      return
    }
    const session = agentStore.sessionVersion
    clearingHistory = true
    historyLoadSeq++
    agentStore.invalidateHistory()
    try {
      const response = await fetch('/api/agent/history', { method: 'DELETE' })
      if (session !== agentStore.sessionVersion) return
      if (response.status === 401) {
        handleUnauthorized()
        return
      }
      if (!response.ok) {
        throw new Error(`HTTP error! status: ${response.status}`)
      }
      agentStore.clearMessages()
      confirmations.value = []
    } catch (e) {
      console.error('Failed to clear history:', e)
    } finally {
      if (session === agentStore.sessionVersion) {
        historyLoadSeq++
        clearingHistory = false
        agentStore.release('chat')
      }
    }
  }

  // resolveConfirm 把用户的允许/拒绝回执给后端，解除执行流的阻塞。
  // 404 说明确认已超时（后端按拒绝处理）；网络错误时保持 pending 允许重试。
  const resolveConfirm = async (item: ConfirmRequest, approve: boolean) => {
    if (item.state !== 'pending') return
    const session = agentStore.sessionVersion
    try {
      const response = await fetch('/api/agent/confirm', {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({ id: item.id, approve }),
      })
      if (session !== agentStore.sessionVersion) return
      if (response.status === 401) {
        handleUnauthorized()
        return
      }
      if (response.status === 404) {
        item.state = 'expired'
        return
      }
      if (!response.ok) {
        throw new Error(`HTTP error! status: ${response.status}`)
      }
      item.state = approve ? 'approved' : 'rejected'
    } catch (e) {
      if (session !== agentStore.sessionVersion) return
      console.error('Confirm error:', e)
      toast.error(t('agent.confirmFailed'))
    }
  }

  // 后端在 executeTool 结束后才推下一个事件：新 chunk 出现即表示已批准的执行已完成。
  const markApprovedDone = () => {
    for (const item of confirmations.value) {
      if (item.state === 'approved') item.state = 'done'
    }
  }

  const sendMessage = async (userMsg: string, onAccepted?: () => void): Promise<boolean> => {
    if (!userMsg.trim()) return false
    if (isThinking.value) return false
    if (!agentStore.tryAcquire('chat')) {
      toast.warning(t('agent.busy'))
      return false
    }

    const session = agentStore.sessionVersion
    historyLoadSeq++
    isThinking.value = true
    waitingReply.value = true
    agentStore.appendMessage({ role: 'user', content: userMsg })
    // 上一轮会话的确认卡片已失效，清掉避免误操作旧 ID
    confirmations.value = []
    const controller = new AbortController()
    activeStreamController = controller

    try {
      onAccepted?.()
      scrollToBottom()
      if (controller.signal.aborted) return true
      const response = await fetch('/api/agent/chat', {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({
          message: userMsg,
          node_id: getTargetNodeId(),
          history: messages.value.slice(0, -1).map((m) => ({ role: m.role, content: m.content })),
        }),
        signal: controller.signal,
      })

      if (controller.signal.aborted) return true
      if (response.status === 401) {
        handleUnauthorized()
        return true
      }
      if (!response.ok) {
        let serverError = ''
        const text = await response.text()
        if (controller.signal.aborted) return true
        if (text) {
          try {
            const parsed = JSON.parse(text) as { error?: string; message?: string }
            serverError = parsed.error || parsed.message || text
          } catch {
            serverError = text
          }
        }
        const friendly = serverError ? mapFriendlyError(serverError) : `HTTP ${response.status}`
        toast.error(friendly)
        agentStore.appendMessage({
          role: 'assistant',
          content: `**${t('agent.error')}**: ${friendly}`,
        })
        scrollToBottom()
        return true
      }
      if (!response.body) {
        throw new Error('Response body is null')
      }

      let started = false
      let assistantMsgIndex = -1
      let fullContent = ''

      const appendChunk = (text: string) => {
        markApprovedDone()
        fullContent += text
        if (!started) {
          started = true
          waitingReply.value = false
          agentStore.appendMessage({ role: 'assistant', content: fullContent })
          assistantMsgIndex = messages.value.length - 1
        } else if (assistantMsgIndex >= 0) {
          agentStore.updateMessage(assistantMsgIndex, {
            role: 'assistant',
            content: fullContent,
          })
        }
        scrollToBottom()
      }

      await consumeAgentStream(
        response.body,
        (evt) => {
          if (controller.signal.aborted) return
          if (evt.type === 'chunk' && evt.text) {
            appendChunk(evt.text)
          } else if (evt.type === 'confirm' && evt.id) {
            // 执行流暂停等待用户决策：思考气泡消失，确认卡片出现
            waitingReply.value = false
            confirmations.value.push({
              id: evt.id,
              command: evt.command ?? '',
              summary: evt.summary ?? '',
              state: 'pending',
            })
            scrollToBottom()
          } else if (evt.type === 'error' && evt.text) {
            appendChunk(`\n\n**${t('agent.error')}**: ${evt.text}`)
          }
        },
        controller.signal,
      )

      if (!controller.signal.aborted && started && assistantMsgIndex >= 0) {
        agentStore.updateMessage(assistantMsgIndex, {
          role: 'assistant',
          content: fullContent,
        })
      }
      return true
    } catch (error) {
      if (controller.signal.aborted || isAbortError(error)) {
        return true
      }
      console.error('Chat error:', error)
      toast.error(t('agent.connectionError'))
      agentStore.appendMessage({
        role: 'assistant',
        content: `**${t('agent.error')}**: ${t('agent.responseError')}`,
      })
      return true
    } finally {
      if (session === agentStore.sessionVersion) {
        activeStreamController = null
        markApprovedDone()
        // SSE 流已结束，后端不再处理仍 pending 的确认，标记为过期
        for (const item of confirmations.value) {
          if (item.state === 'pending') item.state = 'expired'
        }
        isThinking.value = false
        waitingReply.value = false
        agentStore.release('chat')
      }
    }
  }

  return {
    messages,
    isThinking,
    waitingReply,
    confirmations,
    agentStatus,
    renderMarkdown,
    checkConfig,
    refreshAgentStatus,
    loadHistory,
    clearHistory,
    resolveConfirm,
    sendMessage,
    abortChat,
  }
}
