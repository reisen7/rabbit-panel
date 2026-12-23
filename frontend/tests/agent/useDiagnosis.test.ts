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
  default: { get: vi.fn() },
  getErrorMessage: () => null,
  handleUnauthorized: vi.fn(),
}))

vi.mock('@/features/container/api', async (importOriginal) => {
  const actual = await importOriginal<typeof import('@/features/container/api')>()
  return {
    ...actual,
    containerApi: {
      ...actual.containerApi,
      inspect: vi.fn(),
      streamLogs: vi.fn(),
    },
  }
})

vi.mock('@/features/node/api', () => ({
  nodesApi: { list: vi.fn() },
}))

vi.mock('@/features/agent/api', async (importOriginal) => {
  const actual = await importOriginal<typeof import('@/features/agent/api')>()
  return {
    ...actual,
    checkAgentConfig: vi.fn(),
    streamDiagnosis: vi.fn(),
  }
})

import { useDiagnosis } from '@/features/agent/useDiagnosis'
import { useAgentStore } from '@/features/agent/store'
import { checkAgentConfig, streamDiagnosis } from '@/features/agent/api'
import { containerApi } from '@/features/container/api'
import { nodesApi } from '@/features/node/api'
import request, { handleUnauthorized } from '@/utils/request'
import { toast } from '@/composables/useToast'
import { useFloatWindowsStore } from '@/layouts/floatWindows'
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
    env: [{ key: 'DB_PASSWORD', value: 'env-password-value' }],
    labels: { token: 'label-secret-value' },
    cmd: ['sh', '-c', 'echo cmd-secret-value'],
    entrypoint: ['/entrypoint-secret-value'],
    logOptions: { secret: 'logopt-secret-value' },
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

const target = { nodeId: 'node-1', nodeName: 'master', containerId: 'cid-1', containerName: 'web' }

async function flushMicrotasks(): Promise<void> {
  for (let index = 0; index < 12; index++) {
    await Promise.resolve()
  }
}

describe('useDiagnosis', () => {
  beforeEach(() => {
    setActivePinia(createPinia())
    vi.clearAllMocks()
    vi.mocked(checkAgentConfig).mockResolvedValue({ status: 'ready', unauthorized: false })
    vi.mocked(streamDiagnosis).mockResolvedValue(undefined)
    vi.mocked(containerApi.inspect).mockResolvedValue(makeContainerConfig())
    vi.mocked(containerApi.streamLogs).mockResolvedValue(undefined)
    vi.mocked(nodesApi.list).mockResolvedValue([])
  })

  afterEach(() => {
    vi.useRealTimers()
    vi.unstubAllGlobals()
  })

  it('opens a settings hint without streaming when the agent is disabled', async () => {
    vi.mocked(checkAgentConfig).mockResolvedValue({ status: 'disabled', unauthorized: false })
    const diagnosis = useDiagnosis()
    const store = useAgentStore()
    const floatWindows = useFloatWindowsStore()

    await diagnosis.diagnoseLogs(target, ['ERROR boom'])

    expect(store.diagnosisOpen).toBe(true)
    expect(store.diagnosisNeedsSettings).toBe(true)
    expect(store.diagnosisStatus).toBe('error')
    expect(store.diagnosisError).toBe('agent.disabledHint')
    expect(store.diagnosisNotices).toContain('agent.disabledHint')
    expect(vi.mocked(toast.warning)).toHaveBeenCalledWith('agent.disabledHint')
    expect(floatWindows.active).toBe('agent')
    expect(containerApi.inspect).not.toHaveBeenCalled()
    expect(streamDiagnosis).not.toHaveBeenCalled()
    expect(store.activity).toBe('idle')
  })

  it('opens a settings hint without streaming when the agent config is incomplete', async () => {
    vi.mocked(checkAgentConfig).mockResolvedValue({ status: 'incomplete', unauthorized: false })
    const diagnosis = useDiagnosis()
    const store = useAgentStore()

    await diagnosis.diagnoseLogs(target, ['ERROR boom'])

    expect(store.diagnosisOpen).toBe(true)
    expect(store.diagnosisNeedsSettings).toBe(true)
    expect(store.diagnosisStatus).toBe('error')
    expect(store.diagnosisError).toBe('agent.incompleteHint')
    expect(store.diagnosisNotices).toContain('agent.incompleteHint')
    expect(vi.mocked(toast.warning)).toHaveBeenCalledWith('agent.incompleteHint')
    expect(streamDiagnosis).not.toHaveBeenCalled()
    expect(store.activity).toBe('idle')
  })

  it('shows an error toast and releases the lock on config network failure', async () => {
    vi.mocked(checkAgentConfig).mockResolvedValue({ status: 'error', unauthorized: false })
    const diagnosis = useDiagnosis()
    const store = useAgentStore()

    await diagnosis.diagnoseLogs(target, ['ERROR boom'])

    expect(vi.mocked(toast.error)).toHaveBeenCalledWith('agent.diagnosisStatusFailed')
    expect(streamDiagnosis).not.toHaveBeenCalled()
    expect(store.diagnosisOpen).toBe(false)
    expect(store.activity).toBe('idle')
    expect(store.tryAcquire('chat')).toBe(true)
    store.release('chat')
  })

  it('degrades after the 5s inspect timeout and still diagnoses logs with a notice', async () => {
    vi.useFakeTimers()
    vi.mocked(containerApi.inspect).mockImplementation(
      (_containerId, _nodeId, options) =>
        new Promise<ContainerConfig>((_resolve, reject) => {
          options?.signal?.addEventListener('abort', () => {
            reject(new DOMException('Aborted', 'AbortError'))
          })
        }),
    )
    const diagnosis = useDiagnosis()
    const store = useAgentStore()

    const pending = diagnosis.diagnoseLogs(target, ['ERROR boom'])
    await vi.advanceTimersByTimeAsync(0)
    expect(containerApi.inspect).toHaveBeenCalledTimes(1)
    const inspectOptions = vi.mocked(containerApi.inspect).mock.calls[0]?.[2]
    expect(inspectOptions?.timeout).toBe(5000)
    expect(inspectOptions?.suppressErrorMessage).toBe(true)

    await vi.advanceTimersByTimeAsync(5000)
    await pending

    expect(store.diagnosisNotices).toContain('agent.diagnosisInspectUnavailable')
    expect(streamDiagnosis).toHaveBeenCalledTimes(1)
    const payload = vi.mocked(streamDiagnosis).mock.calls[0]?.[0]
    expect(payload?.message).toContain('agent.diagnosisInspectUnavailable')
    expect(payload?.message).toContain('ERROR boom')
    expect(store.diagnosisStatus).toBe('done')
    expect(store.activity).toBe('idle')
  })

  it('aborts during preparingDiagnosis when preparation is cancelled', async () => {
    vi.mocked(containerApi.inspect).mockImplementation(
      (_containerId, _nodeId, options) =>
        new Promise<ContainerConfig>((_resolve, reject) => {
          options?.signal?.addEventListener('abort', () => {
            reject(new DOMException('Aborted', 'AbortError'))
          })
        }),
    )
    const diagnosis = useDiagnosis()
    const store = useAgentStore()

    const pending = diagnosis.diagnoseLogs(target, ['ERROR boom'])
    await flushMicrotasks()
    expect(store.activity).toBe('preparingDiagnosis')
    expect(containerApi.inspect).toHaveBeenCalledTimes(1)

    diagnosis.cancelPreparation()
    await pending

    expect(streamDiagnosis).not.toHaveBeenCalled()
    expect(store.diagnosisStatus).toBe('cancelled')
    expect(store.activity).toBe('idle')
  })

  it('does not abort once diagnosing starts and keeps the target frozen', async () => {
    let streamSignal: AbortSignal | undefined
    let finishStream: () => void = () => {
      throw new Error('stream did not start')
    }
    vi.mocked(streamDiagnosis).mockImplementation((_payload, options) => {
      streamSignal = options.signal
      return new Promise<void>((resolve) => {
        finishStream = resolve
      })
    })
    const diagnosis = useDiagnosis()
    const store = useAgentStore()
    const mutableTarget = { ...target }
    const mutableLines = ['ERROR boom']

    const pending = diagnosis.diagnoseLogs(mutableTarget, mutableLines)
    mutableTarget.containerName = 'mutated-container'
    mutableLines[0] = 'mutated log line'
    await flushMicrotasks()

    expect(streamDiagnosis).toHaveBeenCalledTimes(1)
    expect(store.activity).toBe('diagnosing')
    const payload = vi.mocked(streamDiagnosis).mock.calls[0]?.[0]
    expect(payload?.message).toContain('web')
    expect(payload?.message).not.toContain('mutated')
    const labelBeforeCancel = store.diagnosisTargetLabel

    diagnosis.cancelPreparation()

    expect(streamSignal?.aborted).toBe(false)
    expect(store.activity).toBe('diagnosing')
    expect(store.diagnosisTargetLabel).toBe(labelBeforeCancel)

    finishStream()
    await pending
    expect(store.diagnosisStatus).toBe('done')
    expect(store.activity).toBe('idle')
  })

  it('rejects concurrent diagnosis requests while preparing and warns once', async () => {
    let resolveInspect: (config: ContainerConfig) => void = () => {
      throw new Error('inspect did not start')
    }
    vi.mocked(containerApi.inspect).mockImplementation(
      () =>
        new Promise<ContainerConfig>((resolve) => {
          resolveInspect = resolve
        }),
    )
    const diagnosis = useDiagnosis()
    const store = useAgentStore()

    const first = diagnosis.diagnoseLogs(target, ['ERROR boom'])
    await flushMicrotasks()
    expect(store.activity).toBe('preparingDiagnosis')
    expect(containerApi.inspect).toHaveBeenCalledTimes(1)

    await diagnosis.diagnoseLogs(target, ['ERROR second'])

    expect(vi.mocked(toast.warning)).toHaveBeenCalledWith('agent.busy')
    expect(checkAgentConfig).toHaveBeenCalledTimes(1)
    expect(containerApi.inspect).toHaveBeenCalledTimes(1)
    expect(streamDiagnosis).not.toHaveBeenCalled()
    expect(store.activity).toBe('preparingDiagnosis')

    resolveInspect(makeContainerConfig())
    await first

    expect(streamDiagnosis).toHaveBeenCalledTimes(1)
    expect(store.diagnosisStatus).toBe('done')
    expect(store.activity).toBe('idle')
  })

  it('rejects concurrent diagnosis requests while diagnosing without starting another stream', async () => {
    let finishStream: () => void = () => {
      throw new Error('stream did not start')
    }
    vi.mocked(streamDiagnosis).mockImplementation(
      () =>
        new Promise<void>((resolve) => {
          finishStream = resolve
        }),
    )
    const diagnosis = useDiagnosis()
    const store = useAgentStore()

    const first = diagnosis.diagnoseLogs(target, ['ERROR boom'])
    await flushMicrotasks()
    expect(store.activity).toBe('diagnosing')

    await diagnosis.diagnoseLogs(target, ['ERROR second'])

    expect(vi.mocked(toast.warning)).toHaveBeenCalledWith('agent.busy')
    expect(checkAgentConfig).toHaveBeenCalledTimes(1)
    expect(containerApi.inspect).toHaveBeenCalledTimes(1)
    expect(streamDiagnosis).toHaveBeenCalledTimes(1)
    expect(store.activity).toBe('diagnosing')

    finishStream()
    await first
    expect(store.activity).toBe('idle')
  })

  it('handles a 401 during inspect without starting a diagnosis stream', async () => {
    vi.mocked(containerApi.inspect).mockRejectedValue({ status: 401 })
    const diagnosis = useDiagnosis()
    const store = useAgentStore()

    await diagnosis.diagnoseLogs(target, ['ERROR boom'])

    expect(handleUnauthorized).toHaveBeenCalledTimes(1)
    expect(streamDiagnosis).not.toHaveBeenCalled()
    expect(store.diagnosisOpen).toBe(false)
    expect(store.activity).toBe('idle')
  })

  it('handles a 401 during streamLogs in alert diagnosis without starting a diagnosis stream', async () => {
    vi.mocked(containerApi.inspect).mockResolvedValue(makeContainerConfig())
    vi.mocked(containerApi.streamLogs).mockRejectedValue({ status: 401 })
    const diagnosis = useDiagnosis()
    const store = useAgentStore()
    const record = makeAlertRecord()

    await diagnosis.diagnoseAlert(record)

    expect(nodesApi.list).toHaveBeenCalledTimes(1)
    expect(containerApi.inspect).toHaveBeenCalledTimes(1)
    expect(containerApi.streamLogs).toHaveBeenCalledTimes(1)
    expect(handleUnauthorized).toHaveBeenCalledTimes(1)
    expect(streamDiagnosis).not.toHaveBeenCalled()
    expect(store.diagnosisOpen).toBe(false)
    expect(store.activity).toBe('idle')
  })

  it('sets diagnosisStatus error and a sanitized diagnosisError on SSE error', async () => {
    vi.mocked(streamDiagnosis).mockRejectedValue(
      new Error('upstream failed token=topsecret Authorization: Bearer bearer-secret'),
    )
    const diagnosis = useDiagnosis()
    const store = useAgentStore()

    await diagnosis.diagnoseLogs(target, ['ERROR boom'])

    expect(store.diagnosisOpen).toBe(true)
    expect(store.diagnosisStatus).toBe('error')
    expect(store.diagnosisError).toContain('[REDACTED]')
    expect(store.diagnosisError).not.toContain('topsecret')
    expect(store.diagnosisError).not.toContain('bearer-secret')
    expect(store.activity).toBe('idle')
  })

  it('handles a real fetch 401 in containerApi.streamLogs during alert diagnosis (H1)', async () => {
    const actualContainerApi = await vi.importActual<typeof import('@/features/container/api')>(
      '@/features/container/api',
    )
    vi.mocked(containerApi.streamLogs).mockImplementation(actualContainerApi.containerApi.streamLogs)
    const fetchMock = vi.fn(async (input: RequestInfo | URL) => {
      const url = String(input)
      if (url.startsWith('/api/containers/logs')) {
        return new Response('unauthorized', { status: 401 })
      }
      if (url.startsWith('/api/agent/diagnose')) {
        return new Response('unexpected diagnosis call', { status: 200 })
      }
      throw new Error(`unexpected fetch ${url}`)
    })
    vi.stubGlobal('fetch', fetchMock)
    const diagnosis = useDiagnosis()
    const store = useAgentStore()

    await diagnosis.diagnoseAlert(makeAlertRecord())

    expect(handleUnauthorized).toHaveBeenCalledTimes(1)
    expect(streamDiagnosis).not.toHaveBeenCalled()
    expect(
      fetchMock.mock.calls.some(([input]) => String(input).startsWith('/api/agent/diagnose')),
    ).toBe(false)
    expect(store.diagnosisOpen).toBe(false)
    expect(store.activity).toBe('idle')
  })

  it('does not swallow a 401 from nodesApi.list during alert diagnosis (H1)', async () => {
    vi.mocked(nodesApi.list).mockRejectedValue({ response: { status: 401 } })
    const fetchMock = vi.fn(async (input: RequestInfo | URL) => {
      throw new Error(`unexpected fetch ${String(input)}`)
    })
    vi.stubGlobal('fetch', fetchMock)
    const diagnosis = useDiagnosis()
    const store = useAgentStore()

    await diagnosis.diagnoseAlert(makeAlertRecord())

    expect(handleUnauthorized).toHaveBeenCalledTimes(1)
    expect(containerApi.inspect).not.toHaveBeenCalled()
    expect(containerApi.streamLogs).not.toHaveBeenCalled()
    expect(streamDiagnosis).not.toHaveBeenCalled()
    expect(fetchMock).not.toHaveBeenCalled()
    expect(store.diagnosisOpen).toBe(false)
    expect(store.activity).toBe('idle')
  })

  it('aborts the node lookup at timeout and still handles a racing late 401', async () => {
    vi.useFakeTimers()
    const actual = await vi.importActual<typeof import('@/features/node/api')>('@/features/node/api')
    vi.mocked(nodesApi.list).mockImplementationOnce(actual.nodesApi.list)
    vi.mocked(request.get).mockImplementationOnce(() => new Promise((_, reject) => {
      setTimeout(() => reject({ response: { status: 401 } }), 5100)
    }))
    const pending = useDiagnosis().diagnoseAlert(makeAlertRecord())
    await flushMicrotasks()
    const signal = vi.mocked(nodesApi.list).mock.calls[0]?.[0]?.signal
    expect(signal?.aborted).toBe(false)
    expect(request.get).toHaveBeenCalledWith('/nodes', { suppressErrorMessage: true, signal })
    await vi.advanceTimersByTimeAsync(5000)
    expect(signal?.aborted).toBe(true)
    expect(containerApi.inspect).not.toHaveBeenCalled()
    await vi.advanceTimersByTimeAsync(100)
    await pending
    expect(handleUnauthorized).toHaveBeenCalledTimes(1)
    expect(containerApi.streamLogs).not.toHaveBeenCalled()
    expect(streamDiagnosis).not.toHaveBeenCalled()
    expect(useAgentStore().diagnosisOpen).toBe(false)
    expect(useAgentStore().activity).toBe('idle')
  })

  it('cancels a pending config check without leaving an idle preparing panel', async () => {
    vi.mocked(checkAgentConfig).mockImplementationOnce(() => new Promise(() => {}))
    const diagnosis = useDiagnosis()
    const store = useAgentStore()
    const pending = diagnosis.diagnoseLogs(target, ['ERROR boom'])
    expect(store.diagnosisStatus).toBe('preparing')
    diagnosis.cancelPreparation()
    await pending
    expect(vi.mocked(checkAgentConfig).mock.calls[0]?.[0]?.signal?.aborted).toBe(true)
    expect(store.diagnosisStatus).toBe('cancelled')
    expect(store.activity).toBe('idle')
    expect(containerApi.inspect).not.toHaveBeenCalled()
    expect(streamDiagnosis).not.toHaveBeenCalled()
    expect(toast.error).not.toHaveBeenCalled()
  })

  it('isolates a newer diagnosis from an earlier run that settles late (H3)', async () => {
    let rejectFirst: (error: unknown) => void = () => {}
    let resolveSecond: () => void = () => {}
    let secondOnChunk: (text: string) => void = () => {}
    let call = 0
    vi.mocked(streamDiagnosis).mockImplementation((_payload, options) => {
      call++
      if (call === 1) {
        return new Promise<void>((_resolve, reject) => {
          rejectFirst = reject
        })
      }
      secondOnChunk = options.onChunk
      return new Promise<void>((resolve) => {
        resolveSecond = resolve
      })
    })
    const diagnosis = useDiagnosis()
    const store = useAgentStore()

    const first = diagnosis.diagnoseLogs(target, ['ERROR first'])
    await flushMicrotasks()
    expect(store.diagnosisStatus).toBe('streaming')
    expect(streamDiagnosis).toHaveBeenCalledTimes(1)

    store.closeDiagnosis()
    expect(store.activity).toBe('idle')

    const second = diagnosis.diagnoseLogs(target, ['ERROR second'])
    await flushMicrotasks()
    expect(streamDiagnosis).toHaveBeenCalledTimes(2)
    expect(store.diagnosisOpen).toBe(true)
    expect(store.diagnosisStatus).toBe('streaming')
    expect(store.activity).toBe('diagnosing')

    rejectFirst(new Error('late failure from first diagnosis'))
    await first

    expect(store.diagnosisStatus).toBe('streaming')
    expect(store.activity).toBe('diagnosing')
    expect(store.diagnosisOpen).toBe(true)
    expect(store.diagnosisError).toBe('')

    secondOnChunk('second reply')
    await flushMicrotasks()
    resolveSecond()
    await second

    expect(store.diagnosisStatus).toBe('done')
    expect(store.diagnosisReply).toBe('second reply')
    expect(store.activity).toBe('idle')
  })

  it('sets diagnosisStatus error on an empty HTTP 200 stream (M4)', async () => {
    const actualAgentApi = await vi.importActual<typeof import('@/features/agent/api')>(
      '@/features/agent/api',
    )
    vi.mocked(streamDiagnosis).mockImplementation(actualAgentApi.streamDiagnosis)
    vi.stubGlobal(
      'fetch',
      vi.fn(async () =>
        new Response(
          new ReadableStream<Uint8Array>({
            start(controller) {
              controller.close()
            },
          }),
          { status: 200, headers: { 'Content-Type': 'text/event-stream' } },
        ),
      ),
    )
    const diagnosis = useDiagnosis()
    const store = useAgentStore()

    await diagnosis.diagnoseLogs(target, ['ERROR boom'])

    expect(store.diagnosisStatus).toBe('error')
    expect(store.diagnosisError).toBe('agent.diagnosisFailed')
    expect(store.activity).toBe('idle')
  })

  it('sets diagnosisStatus error on premature EOF without [DONE] (M4)', async () => {
    const actualAgentApi = await vi.importActual<typeof import('@/features/agent/api')>(
      '@/features/agent/api',
    )
    vi.mocked(streamDiagnosis).mockImplementation(actualAgentApi.streamDiagnosis)
    const encoder = new TextEncoder()
    vi.stubGlobal(
      'fetch',
      vi.fn(async () =>
        new Response(
          new ReadableStream<Uint8Array>({
            start(controller) {
              controller.enqueue(encoder.encode('data: {"type":"chunk","text":"partial"}\n\n'))
              controller.close()
            },
          }),
          { status: 200, headers: { 'Content-Type': 'text/event-stream' } },
        ),
      ),
    )
    const diagnosis = useDiagnosis()
    const store = useAgentStore()

    await diagnosis.diagnoseLogs(target, ['ERROR boom'])

    expect(store.diagnosisReply).toBe('partial')
    expect(store.diagnosisStatus).toBe('error')
    expect(store.diagnosisError).toBe('agent.diagnosisFailed')
    expect(store.activity).toBe('idle')
  })

  it('times out a hanging checkAgentConfig after 5s and releases the lock (M7)', async () => {
    vi.useFakeTimers()
    vi.mocked(checkAgentConfig).mockImplementation(() => new Promise(() => {}))
    const diagnosis = useDiagnosis()
    const store = useAgentStore()

    const pending = diagnosis.diagnoseLogs(target, ['ERROR boom'])
    await flushMicrotasks()
    expect(store.activity).toBe('preparingDiagnosis')
    expect(checkAgentConfig).toHaveBeenCalledTimes(1)

    await vi.advanceTimersByTimeAsync(5000)
    await pending

    expect(vi.mocked(toast.error)).toHaveBeenCalledWith('agent.diagnosisStatusFailed')
    expect(streamDiagnosis).not.toHaveBeenCalled()
    expect(store.diagnosisOpen).toBe(false)
    expect(store.activity).toBe('idle')
    expect(store.tryAcquire('chat')).toBe(true)
    store.release('chat')
  })

  it('streams a diagnostic message with zero raw secrets, env values or host mount paths', async () => {
    const config = makeContainerConfig({
      image: 'private.registry/app:v1',
      state: 'running',
      env: [{ key: 'DB_PASSWORD', value: 'env-password-value' }],
      labels: { secret: 'label-secret-value' },
      cmd: ['sh', '-c', 'echo cmd-secret-value'],
      entrypoint: ['/entrypoint-secret-value'],
      logOptions: { labels: 'logopt-secret-value' },
      volumes: [{ host: '/host/secret-data', container: '/data', mode: 'ro' }],
      ports: [{ host: '8080', container: '80/tcp', hostIP: '10.9.8.7' }],
    })
    vi.mocked(containerApi.inspect).mockResolvedValue(config)
    const logs = [
      'INFO startup',
      'DB_PASSWORD=log-password-value',
      'Authorization: Bearer log-bearer-value',
      'Cookie: sessionid=cookie-secret-value',
      'postgres://dbuser:dbpass@dbhost:5432/appdb',
      'eyJhbGciOiJIUzI1NiJ9.eyJzdWIiOiJ1c2VyMSJ9.signaturesecret',
      'api_key=log-api-key-value',
      '-----BEGIN RSA PRIVATE KEY-----',
      'MIIEprivatekeymaterialline1',
      'MIIEprivatekeymaterialline2',
      '-----END RSA PRIVATE KEY-----',
    ]
    const diagnosis = useDiagnosis()

    await diagnosis.diagnoseLogs(target, logs)

    expect(streamDiagnosis).toHaveBeenCalledTimes(1)
    const payload = vi.mocked(streamDiagnosis).mock.calls[0]?.[0]
    expect(payload?.node_id).toBe('node-1')
    const message = payload?.message ?? ''
    expect(message).toContain('private.registry/app:v1')
    expect(message).toContain('web')
    expect(message).toContain('[REDACTED]')
    expect(Array.from(message).length).toBeLessThanOrEqual(12000)
    for (const forbidden of [
      'log-password-value',
      'log-bearer-value',
      'cookie-secret-value',
      'dbuser',
      'dbpass',
      'signaturesecret',
      'log-api-key-value',
      'privatekeymaterialline',
      'env-password-value',
      'label-secret-value',
      'cmd-secret-value',
      'logopt-secret-value',
      '/host/secret-data',
      '10.9.8.7',
    ]) {
      expect(message).not.toContain(forbidden)
    }
  })
})
