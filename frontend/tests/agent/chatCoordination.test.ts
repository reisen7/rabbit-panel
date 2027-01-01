import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { createPinia, setActivePinia } from 'pinia'

vi.mock('@/composables/useToast', () => {
  const toast = {
    success: vi.fn(),
    error: vi.fn(),
    warning: vi.fn(),
    info: vi.fn(),
    loading: vi.fn(),
    dismiss: vi.fn(),
  }
  return { toast, useToast: () => toast }
})

vi.mock('@/composables/useI18n', () => ({
  useI18n: () => ({
    t: (key: string) => key,
    language: { value: 'zh-CN' },
  }),
}))

vi.mock('@/utils/request', () => ({
  default: {},
  handleUnauthorized: vi.fn(),
}))

vi.mock('@/features/container/api', () => ({
  containerApi: {
    inspect: vi.fn(),
    streamLogs: vi.fn(),
  },
}))

vi.mock('@/features/node/api', () => ({
  nodesApi: { list: vi.fn() },
}))

vi.mock('@/features/agent/api', async (importOriginal) => {
  const actual = await importOriginal<typeof import('@/features/agent/api')>()
  return {
    ...actual,
    checkAgentConfig: vi.fn(),
    streamDiagnosis: vi.fn(),
    consumeAgentStream: vi.fn(),
  }
})

import { useAgentChat } from '@/features/agent/useAgentChat'
import { useDiagnosis } from '@/features/agent/useDiagnosis'
import { useAgentStore } from '@/features/agent/store'
import {
  checkAgentConfig,
  consumeAgentStream,
  streamDiagnosis,
} from '@/features/agent/api'
import { containerApi } from '@/features/container/api'
import { nodesApi } from '@/features/node/api'
import { toast } from '@/composables/useToast'
import { setTargetNodeId } from '@/features/node/targetNode'
import type { ContainerConfig } from '@/features/container/types'
import type { NotifyAlertRecord } from '@/features/notify/api'

function makeContainerConfig(overrides: Partial<ContainerConfig> = {}): ContainerConfig {
  return {
    image: 'nginx:latest',
    state: 'running',
    exitCode: 0,
    oomKilled: false,
    restartCount: 2,
    ports: [{ host: '8080', container: '80/tcp', hostIP: '172.17.0.1' }],
    volumes: [{ host: '/var/lib/data', container: '/data', mode: 'ro' }],
    ...overrides,
  } as unknown as ContainerConfig
}

function makeAlertRecord(overrides: Partial<NotifyAlertRecord> = {}): NotifyAlertRecord {
  return {
    id: 1,
    node_id: 'node-1',
    node_name: 'worker',
    container_id: 'cid-1',
    container_name: 'web',
    event_type: 'exit_nonzero',
    title: 'Container exited',
    content: 'exit code 1',
    status: 'sent',
    created_at: '2026-12-23T00:00:00Z',
    ...overrides,
  }
}

function okStreamResponse(): Response {
  return new Response('event-stream-body', {
    status: 200,
    headers: { 'Content-Type': 'text/event-stream' },
  })
}

async function flushMicrotasks(): Promise<void> {
  for (let index = 0; index < 12; index++) {
    await Promise.resolve()
  }
}

const target = { nodeId: 'node-1', nodeName: 'master', containerId: 'cid-1', containerName: 'web' }

describe('agent chat and diagnosis coordination', () => {
  beforeEach(() => {
    setActivePinia(createPinia())
    vi.clearAllMocks()
    setTargetNodeId('node-1')
    vi.mocked(checkAgentConfig).mockResolvedValue({ status: 'ready', unauthorized: false })
    vi.mocked(streamDiagnosis).mockResolvedValue(undefined)
    vi.mocked(consumeAgentStream).mockResolvedValue(undefined)
    vi.mocked(containerApi.inspect).mockResolvedValue(makeContainerConfig())
    vi.mocked(containerApi.streamLogs).mockResolvedValue(undefined)
    vi.mocked(nodesApi.list).mockResolvedValue([])
  })

  afterEach(() => {
    vi.unstubAllGlobals()
    vi.useRealTimers()
    setTargetNodeId('')
  })

  it('strips Markdown trackers, HTML media and unsafe link attributes from chat', () => {
    const { renderMarkdown } = useAgentChat(() => {})
    const root = document.createElement('div')
    root.innerHTML = renderMarkdown([
      '![x](https://evil.example/p.png)',
      '<img src="https://evil.example/p.png">',
      '<svg><image href="https://evil.example/p.png"/></svg>',
      '<video poster="x"></video><audio src="x"></audio><iframe src="x"></iframe>',
      '<object data="x"></object><embed src="x"><style>body { color: red }</style>',
      '<a href="javascript:alert(1)" ping="https://evil.example/" style="color:red">unsafe</a>',
    ].join('\n\n'))
    expect(root.querySelector('img,svg,video,audio,iframe,object,embed,style')).toBeNull()
    expect(root.querySelector('[href],[ping],[style],[src],[poster]')).toBeNull()
  })

  it('preserves formatted chat, code, tables, safe links and tool markers', () => {
    const { renderMarkdown } = useAgentChat(() => {})
    const root = document.createElement('div')
    root.innerHTML = renderMarkdown([
      '# Heading', '**bold** *italic* `code`', '- item', '> quote',
      '```sh\necho ok\n```', '| k |\n| --- |\n| v |',
      '[docs](https://example.com)', '[[TOOL: inspect]]',
    ].join('\n\n'))
    for (const selector of ['h1', 'p strong', 'em', 'p code', 'ul li', 'blockquote', 'pre code', 'table td']) {
      expect(root.querySelector(selector)).not.toBeNull()
    }
    expect(root.querySelector('a')?.getAttribute('href')).toBe('https://example.com')
    expect(root.querySelector('blockquote code')?.textContent).toBe('inspect')
  })

  it('rejects diagnosis while chat is streaming through the global store lock', async () => {
    let finishStream: () => void = () => {
      throw new Error('chat stream did not start')
    }
    vi.mocked(consumeAgentStream).mockImplementation(
      () =>
        new Promise<void>((resolve) => {
          finishStream = resolve
        }),
    )
    const fetchMock = vi.fn(async (input: RequestInfo | URL) => {
      if (String(input) === '/api/agent/chat') return okStreamResponse()
      throw new Error(`unexpected fetch ${String(input)}`)
    })
    vi.stubGlobal('fetch', fetchMock)
    const store = useAgentStore()
    const chat = useAgentChat(() => {})
    const diagnosis = useDiagnosis()

    const chatPromise = chat.sendMessage('hello')
    expect(store.activity).toBe('chat')
    expect(chat.isThinking.value).toBe(true)

    await diagnosis.diagnoseLogs(target, ['ERROR boom'])

    expect(vi.mocked(toast.warning)).toHaveBeenCalledWith('agent.busy')
    expect(checkAgentConfig).not.toHaveBeenCalled()
    expect(containerApi.inspect).not.toHaveBeenCalled()
    expect(streamDiagnosis).not.toHaveBeenCalled()
    expect(store.activity).toBe('chat')

    finishStream()
    await chatPromise
    expect(store.activity).toBe('idle')
  })

  it('rejects chat while diagnosis is busy and preserves the chat draft callback', async () => {
    let finishStream: () => void = () => {
      throw new Error('diagnosis stream did not start')
    }
    vi.mocked(streamDiagnosis).mockImplementation(
      () =>
        new Promise<void>((resolve) => {
          finishStream = resolve
        }),
    )
    const fetchMock = vi.fn()
    vi.stubGlobal('fetch', fetchMock)
    const store = useAgentStore()
    const chat = useAgentChat(() => {})
    const diagnosis = useDiagnosis()

    const diagnosisPromise = diagnosis.diagnoseLogs(target, ['ERROR boom'])
    await flushMicrotasks()
    expect(store.activity).toBe('diagnosing')

    const onAccepted = vi.fn()
    const accepted = await chat.sendMessage('normal chat draft', onAccepted)

    expect(accepted).toBe(false)
    expect(onAccepted).not.toHaveBeenCalled()
    expect(chat.messages.value).toEqual([])
    expect(vi.mocked(toast.warning)).toHaveBeenCalledWith('agent.busy')
    expect(fetchMock).not.toHaveBeenCalled()
    expect(store.activity).toBe('diagnosing')

    finishStream()
    await diagnosisPromise
    expect(store.activity).toBe('idle')
    expect(fetchMock).not.toHaveBeenCalled()
  })

  it('rejects diagnosis while chat is waiting for dangerous-action confirmation', async () => {
    let finishStream: () => void = () => {
      throw new Error('chat stream did not start')
    }
    vi.mocked(consumeAgentStream).mockImplementation((_body, onEvent) => {
      onEvent({ type: 'confirm', id: 'confirm-1', command: 'rm -rf /', summary: 'dangerous' })
      return new Promise<void>((resolve) => {
        finishStream = resolve
      })
    })
    const fetchMock = vi.fn(async (input: RequestInfo | URL) => {
      if (String(input) === '/api/agent/chat') return okStreamResponse()
      throw new Error(`unexpected fetch ${String(input)}`)
    })
    vi.stubGlobal('fetch', fetchMock)
    const store = useAgentStore()
    const chat = useAgentChat(() => {})
    const diagnosis = useDiagnosis()

    const chatPromise = chat.sendMessage('run rm')
    await flushMicrotasks()

    expect(store.activity).toBe('chat')
    expect(chat.isThinking.value).toBe(true)
    expect(chat.confirmations.value).toHaveLength(1)
    expect(chat.confirmations.value[0]?.state).toBe('pending')

    await diagnosis.diagnoseLogs(target, ['ERROR boom'])

    expect(vi.mocked(toast.warning)).toHaveBeenCalledWith('agent.busy')
    expect(streamDiagnosis).not.toHaveBeenCalled()
    expect(containerApi.inspect).not.toHaveBeenCalled()
    expect(store.activity).toBe('chat')

    finishStream()
    await chatPromise
    expect(chat.confirmations.value[0]?.state).toBe('expired')
    expect(store.activity).toBe('idle')
  })

  it('ignores a late loadHistory response once a chat stream is active', async () => {
    let resolveHistory: (response: Response) => void = () => {
      throw new Error('history request did not start')
    }
    const historyPromise = new Promise<Response>((resolve) => {
      resolveHistory = resolve
    })
    let finishStream: () => void = () => {
      throw new Error('chat stream did not start')
    }
    vi.mocked(consumeAgentStream).mockImplementation(
      () =>
        new Promise<void>((resolve) => {
          finishStream = resolve
        }),
    )
    const fetchMock = vi.fn((input: RequestInfo | URL) => {
      const url = String(input)
      if (url === '/api/agent/history') return historyPromise
      if (url === '/api/agent/chat') return Promise.resolve(okStreamResponse())
      return Promise.reject(new Error(`unexpected fetch ${url}`))
    })
    vi.stubGlobal('fetch', fetchMock)
    const store = useAgentStore()
    const chat = useAgentChat(() => {})

    const historyLoad = chat.loadHistory()
    const chatPromise = chat.sendMessage('hello')
    expect(store.activity).toBe('chat')
    expect(chat.messages.value).toEqual([{ role: 'user', content: 'hello' }])

    resolveHistory(
      new Response(JSON.stringify([{ role: 'user', content: 'old history' }]), { status: 200 }),
    )
    await historyLoad
    await flushMicrotasks()

    expect(chat.messages.value).toEqual([{ role: 'user', content: 'hello' }])
    expect(chat.messages.value.some((message) => message.content === 'old history')).toBe(false)

    finishStream()
    await chatPromise
    expect(chat.messages.value).toEqual([{ role: 'user', content: 'hello' }])
    expect(store.activity).toBe('idle')
  })

  it('never calls chat history endpoints during diagnosis', async () => {
    const fetchMock = vi.fn(() => {
      throw new Error('diagnosis must not call fetch')
    })
    vi.stubGlobal('fetch', fetchMock)
    const diagnosis = useDiagnosis()

    await diagnosis.diagnoseLogs(target, ['ERROR boom'])
    await diagnosis.diagnoseAlert(makeAlertRecord())

    expect(fetchMock).not.toHaveBeenCalled()
    expect(streamDiagnosis).toHaveBeenCalledTimes(2)
  })

  it('discards earlier history and blocks new loads until deletion completes', async () => {
    let finishGet!: (response: Response) => void
    let finishDelete!: (response: Response) => void
    const fetchMock = vi.fn()
      .mockImplementationOnce(() => new Promise<Response>((resolve) => { finishGet = resolve }))
      .mockImplementationOnce(() => new Promise<Response>((resolve) => { finishDelete = resolve }))
      .mockResolvedValueOnce(Response.json([{ role: 'user', content: 'fresh' }]))
    vi.stubGlobal('fetch', fetchMock)
    const chat = useAgentChat(() => {})
    chat.messages.value = [{ role: 'user', content: 'old' }]
    const loading = chat.loadHistory()
    const clearing = chat.clearHistory()
    await chat.loadHistory()
    expect(fetchMock).toHaveBeenCalledTimes(2)
    expect(fetchMock).toHaveBeenLastCalledWith('/api/agent/history', { method: 'DELETE' })
    finishDelete(new Response(null, { status: 204 }))
    await clearing
    finishGet(Response.json([{ role: 'user', content: 'deleted' }]))
    await loading
    expect(chat.messages.value).toEqual([])
    await chat.loadHistory()
    expect(chat.messages.value).toEqual([{ role: 'user', content: 'fresh' }])
  })

  it('blocks sendMessage while clearHistory is in flight (M6)', async () => {
    let resolveDelete: (response: Response) => void = () => {}
    const deletePromise = new Promise<Response>((resolve) => {
      resolveDelete = resolve
    })
    const fetchMock = vi.fn((input: RequestInfo | URL, init?: RequestInit) => {
      const url = String(input)
      if (url === '/api/agent/history' && init?.method === 'DELETE') return deletePromise
      if (url === '/api/agent/chat') return Promise.resolve(okStreamResponse())
      return Promise.reject(new Error(`unexpected fetch ${url}`))
    })
    vi.stubGlobal('fetch', fetchMock)
    const store = useAgentStore()
    const chat = useAgentChat(() => {})

    const clearing = chat.clearHistory()
    expect(store.activity).toBe('chat')
    await flushMicrotasks()

    const onAccepted = vi.fn()
    const accepted = await chat.sendMessage('new message', onAccepted)

    expect(accepted).toBe(false)
    expect(onAccepted).not.toHaveBeenCalled()
    expect(chat.messages.value).toEqual([])
    expect(vi.mocked(toast.warning)).toHaveBeenCalledWith('agent.busy')
    expect(fetchMock).toHaveBeenCalledTimes(1)
    expect(fetchMock.mock.calls[0]?.[0]).toBe('/api/agent/history')

    resolveDelete(new Response('{}', { status: 200 }))
    await clearing

    expect(store.activity).toBe('idle')
    expect(chat.messages.value).toEqual([])
    expect(fetchMock).toHaveBeenCalledTimes(1)
  })

  it('shares history between page and float consumers so clearing one prevents stale resend', async () => {
    const fetchMock = vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
      const url = String(input)
      if (url === '/api/agent/history' && (!init?.method || init.method === 'GET')) {
        return Response.json([{ role: 'user', content: 'deleted-history-secret' }])
      }
      if (url === '/api/agent/history' && init?.method === 'DELETE') {
        return new Response(null, { status: 204 })
      }
      if (url === '/api/agent/chat' && init?.method === 'POST') return okStreamResponse()
      throw new Error(`unexpected fetch ${url}`)
    })
    vi.stubGlobal('fetch', fetchMock)
    const store = useAgentStore()
    const page = useAgentChat(() => {})
    const float = useAgentChat(() => {})

    await page.loadHistory()
    expect(page.messages.value).toEqual([{ role: 'user', content: 'deleted-history-secret' }])
    expect(float.messages.value).toEqual([{ role: 'user', content: 'deleted-history-secret' }])

    await float.clearHistory()
    expect(page.messages.value).toEqual([])
    expect(float.messages.value).toEqual([])
    expect(store.historyLoaded).toBe(false)

    const accepted = await page.sendMessage('fresh question')
    expect(accepted).toBe(true)
    const chatCall = fetchMock.mock.calls.find(([url]) => String(url) === '/api/agent/chat')
    expect(chatCall).toBeDefined()
    const body = JSON.parse(String(chatCall?.[1]?.body)) as { history: unknown[] }
    expect(body.history).toEqual([])
    expect(JSON.stringify(body)).not.toContain('deleted-history-secret')
  })

  it('closeDiagnosis aborts active diagnosis, clears state and releases the lock', async () => {
    let streamSignal: AbortSignal | undefined
    vi.mocked(streamDiagnosis).mockImplementation((_payload, options) => {
      streamSignal = options.signal
      return new Promise<void>((_resolve, reject) => {
        options.signal.addEventListener('abort', () => {
          reject(Object.assign(new Error('aborted'), { name: 'AbortError' }))
        })
      })
    })
    const store = useAgentStore()
    const diagnosis = useDiagnosis()

    const pending = diagnosis.diagnoseLogs(target, ['ERROR boom'])
    await flushMicrotasks()

    expect(store.diagnosisOpen).toBe(true)
    expect(store.diagnosisTitle).toBe('agent.diagnosisTitle')
    expect(store.diagnosisTargetLabel).toContain('web')
    const signal = streamSignal
    expect(signal).toBeDefined()

    store.closeDiagnosis()
    await pending

    expect(signal?.aborted).toBe(true)
    expect(store.diagnosisOpen).toBe(false)
    expect(store.diagnosisTitle).toBe('')
    expect(store.diagnosisTargetLabel).toBe('')
    expect(store.diagnosisSummary).toBe('')
    expect(store.diagnosisReply).toBe('')
    expect(store.diagnosisStatus).toBe('idle')
    expect(store.diagnosisError).toBe('')
    expect(store.diagnosisNotices).toEqual([])
    expect(store.diagnosisNeedsSettings).toBe(false)
    expect(store.activity).toBe('idle')

    // Another diagnosis can run after the lock is released.
    vi.mocked(streamDiagnosis).mockResolvedValue(undefined)
    await diagnosis.diagnoseLogs(target, ['ERROR again'])
    expect(streamDiagnosis).toHaveBeenCalledTimes(2)
    expect(store.diagnosisStatus).toBe('done')
    expect(store.activity).toBe('idle')

    // Chat can also run after the lock is released.
    const fetchMock = vi.fn(async (input: RequestInfo | URL) => {
      if (String(input) === '/api/agent/chat') return okStreamResponse()
      throw new Error(`unexpected fetch ${String(input)}`)
    })
    vi.stubGlobal('fetch', fetchMock)
    const chat = useAgentChat(() => {})
    const accepted = await chat.sendMessage('after close')
    expect(accepted).toBe(true)
    expect(fetchMock).toHaveBeenCalledWith('/api/agent/chat', expect.objectContaining({ method: 'POST' }))
    expect(store.activity).toBe('idle')
  })
})
