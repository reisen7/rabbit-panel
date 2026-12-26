import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { enableAutoUnmount, flushPromises, mount } from '@vue/test-utils'
import { nextTick } from 'vue'
import { createPinia } from 'pinia'

const agentChatMock = vi.hoisted(() => ({
  scrollToBottom: null as (() => void) | null,
  messages: [
    { role: 'assistant' as const, content: 'previous reply' },
    { role: 'user' as const, content: 'previous message' },
  ],
}))

vi.mock('vue-router', () => ({
  useRouter: () => ({ push: vi.fn() }),
}))

vi.mock('vue-i18n', () => ({
  useI18n: () => ({ t: (key: string) => key }),
}))

vi.mock('@/features/agent/useAgentChat', async () => {
  const { ref } = await import('vue')
  return {
    useAgentChat: (scrollToBottom: () => void) => {
      agentChatMock.scrollToBottom = scrollToBottom
      return {
        messages: ref(agentChatMock.messages),
        isThinking: ref(false),
        waitingReply: ref(false),
        confirmations: ref([]),
        agentStatus: ref('ready'),
        renderMarkdown: (text: string) => text,
        refreshAgentStatus: vi.fn(),
        loadHistory: vi.fn(),
        resolveConfirm: vi.fn(),
        sendMessage: vi.fn(),
      }
    },
  }
})

import AgentChat from '@/features/agent/AgentChat.vue'

enableAutoUnmount(afterEach)

function setScrollableMetrics(element: HTMLElement, scrollHeight: number): void {
  Object.defineProperty(element, 'scrollHeight', {
    configurable: true,
    value: scrollHeight,
  })
}

async function mountAgentChat() {
  const wrapper = mount(AgentChat, {
    global: { plugins: [createPinia()] },
    attachTo: document.body,
  })
  await flushPromises()
  const messagesEl = wrapper.find('.overflow-y-auto').element as HTMLElement
  return { wrapper, messagesEl }
}

describe('AgentChat scrolling', () => {
  beforeEach(() => {
    agentChatMock.scrollToBottom = null
    vi.clearAllMocks()
  })

  it('does not reset scrollTop when the user types after scrolling up', async () => {
    const { wrapper, messagesEl } = await mountAgentChat()
    setScrollableMetrics(messagesEl, 1200)
    messagesEl.scrollTop = 80

    await wrapper.find('textarea').setValue('a new draft')
    await flushPromises()
    await nextTick()

    expect(messagesEl.scrollTop).toBe(80)
  })

  it('still scrolls to the bottom when the chat hook reports new content', async () => {
    const { messagesEl } = await mountAgentChat()
    setScrollableMetrics(messagesEl, 1200)
    messagesEl.scrollTop = 80

    agentChatMock.scrollToBottom?.()
    await nextTick()
    await flushPromises()

    expect(messagesEl.scrollTop).toBe(1200)
  })
})
