import { describe, it, expect, vi, beforeEach, afterEach } from 'vitest'
import { createPinia, setActivePinia } from 'pinia'
import { containerApi } from '@/features/container/api'
import { setTargetNodeId } from '@/features/node/targetNode'
import { useNodesStore } from '@/features/node/store'
import type { NodeInfo } from '@/features/node/types'
import { useContainerCreateStore } from '@/features/container/createStore'

vi.mock('@/composables/useToast', () => ({
  toast: {
    success: vi.fn(),
    error: vi.fn(),
    warning: vi.fn(),
    info: vi.fn(),
    loading: vi.fn(),
    dismiss: vi.fn(),
  },
}))

vi.mock('@/composables/useI18n', () => ({
  useI18n: () => ({
    t: (key: string) => key,
  }),
}))

import { toast } from '@/composables/useToast'

const form = {
  image: 'nginx:latest',
  name: 'web',
  restart: 'no',
  network: 'bridge',
  ports: [],
  volumes: [],
  envs: [],
}
const payload = {
  image: 'nginx:latest',
  name: 'web',
  restart: 'no',
  network: 'bridge',
  ports: [],
  volumes: [],
  env: [],
}

describe('containerCreate store', () => {
  beforeEach(() => {
    setActivePinia(createPinia())
    vi.clearAllMocks()
    setTargetNodeId('')
  })

  afterEach(() => {
    vi.restoreAllMocks()
    vi.unstubAllGlobals()
    setTargetNodeId('')
  })

  it('start sets streaming state and appends logs', async () => {
    vi.spyOn(containerApi, 'createStream').mockImplementation(async (_p, onMessage, _signal) => {
      expect(useContainerCreateStore().isStreaming).toBe(true)
      onMessage({ type: 'log', message: 'pulling image' })
      return { container_id: 'abc' }
    })
    const store = useContainerCreateStore()
    await store.start(form, payload)
    expect(store.streamLogs).toHaveLength(1)
    expect(store.streamLogs[0].message).toBe('pulling image')
    expect(store.lastForm?.image).toBe('nginx:latest')
  })

  it('success resets flags, bumps createdSignal, toasts once, keeps minimized', async () => {
    vi.spyOn(containerApi, 'createStream').mockResolvedValue({ container_id: 'abc' })
    const store = useContainerCreateStore()
    store.minimize()
    const before = store.createdSignal
    await store.start(form, payload)
    expect(store.loading).toBe(false)
    expect(store.isStreaming).toBe(false)
    expect(store.createdSignal).toBe(before + 1)
    expect(store.minimized).toBe(true)
    expect(toast.success).toHaveBeenCalledTimes(1)

    store.reset()
    await store.start(form, payload)
    expect(store.minimized).toBe(false)
  })

  it('minimize/restore/consumeRestore keep state without components', async () => {
    let resolveStream: (v: unknown) => void = () => {}
    vi.spyOn(containerApi, 'createStream').mockImplementation((_p, _onMessage, _signal) => new Promise((r) => { resolveStream = r }))
    const store = useContainerCreateStore()
    const task = store.start(form, payload)
    store.minimize()
    expect(store.minimized).toBe(true)
    expect(store.isStreaming).toBe(true)
    store.restore()
    expect(store.minimized).toBe(false)
    expect(store.restorePending).toBe(true)
    expect(store.consumeRestore()).toBe(true)
    expect(store.consumeRestore()).toBe(false)
    resolveStream({})
    await task
  })

  it('cancel aborts, appends cancel log, clears flags', async () => {
    let capturedSignal: AbortSignal | undefined
    vi.spyOn(containerApi, 'createStream').mockImplementation((_p, _onMessage, signal) => {
      capturedSignal = signal
      return new Promise((_, reject) => {
        signal.addEventListener('abort', () => reject(Object.assign(new Error('aborted'), { name: 'AbortError' })))
      })
    })
    const store = useContainerCreateStore()
    const task = store.start(form, payload)
    store.cancel()
    expect(capturedSignal?.aborted).toBe(true)
    expect(store.loading).toBe(false)
    expect(store.isStreaming).toBe(false)
    expect(store.streamLogs[store.streamLogs.length - 1].message).toBe('container.createCancelled')
    await task
  })

  it('reset is a no-op while running, clears when idle', async () => {
    vi.spyOn(containerApi, 'createStream').mockImplementation(async (_p, onMessage) => {
      onMessage({ type: 'log', message: 'pulling image' })
      return { container_id: 'abc' }
    })
    const store = useContainerCreateStore()
    const task = store.start(form, payload)
    store.reset()
    expect(store.isStreaming).toBe(true)
    await task
    expect(store.streamLogs).toHaveLength(1)
    store.reset()
    expect(store.streamLogs).toHaveLength(0)
    expect(store.minimized).toBe(false)
  })

  it.each([400, 500])('records a real pre-SSE HTTP %i response in the log and toast', async (status) => {
    vi.stubGlobal('fetch', vi.fn().mockResolvedValue(Response.json({ error: 'Docker rejected the mapping' }, { status })))
    const store = useContainerCreateStore()

    await store.start(form, payload)

    expect(store.status).toBe('error')
    expect(store.errorMessage).toBe('Docker rejected the mapping')
    expect(store.streamLogs).toEqual([{ type: 'error', message: 'Docker rejected the mapping' }])
    expect(store.loading).toBe(false)
    expect(toast.error).toHaveBeenCalledExactlyOnceWith('Docker rejected the mapping')
    expect(toast.success).not.toHaveBeenCalled()
  })

  it('pins the wire header to the original target even on retry after a minimized node switch', async () => {
    const nodes = useNodesStore()
    nodes.nodes = [{ id: 'a', name: 'Node A' }, { id: 'b', name: 'Node B' }] as NodeInfo[]
    setTargetNodeId('a')
    const store = useContainerCreateStore()
    store.bindTargetNode()

    const fetchRequest = vi.fn().mockImplementation(() => new Response('invalid port mapping', { status: 400 }))
    vi.stubGlobal('fetch', fetchRequest)
    const original = store.start(form, payload)
    store.minimize()
    setTargetNodeId('b')
    await original

    expect(store.targetNodeId).toBe('a')
    expect(store.targetNodeName).toBe('Node A')
    store.restore()
    expect(store.consumeRestore()).toBe(true)
    await store.start(form, payload)

    expect(fetchRequest.mock.calls.map(([, options]) => new Headers(options.headers).get('X-Target-Node')))
      .toEqual(['a', 'a'])
  })

  it('resetSession aborts active stream, ignores late callbacks and clears sensitive task state', async () => {
    let capturedSignal: AbortSignal | undefined
    let emitLog: ((entry: { type: string; message: string }) => void) | undefined
    vi.spyOn(containerApi, 'createStream').mockImplementation((_p, onMessage, signal) => {
      capturedSignal = signal
      emitLog = onMessage
      return new Promise((_, reject) => {
        signal.addEventListener('abort', () => reject(Object.assign(new Error('aborted'), { name: 'AbortError' })))
      })
    })
    const store = useContainerCreateStore()
    store.minimize()
    store.requestPrefill({
      ...form,
      envs: [{ key: 'DB_PASSWORD', value: 'session-secret-value' }],
    })
    const task = store.start(
      { ...form, envs: [{ key: 'API_TOKEN', value: 'last-form-secret' }] },
      payload,
    )
    expect(store.isStreaming).toBe(true)
    expect(store.hasTaskState).toBe(true)

    store.resetSession()

    expect(capturedSignal?.aborted).toBe(true)
    expect(store.loading).toBe(false)
    expect(store.hasTaskState).toBe(false)
    expect(store.minimized).toBe(false)
    expect(store.lastForm).toBeNull()
    expect(store.pendingPrefill).toBeNull()
    expect(store.status).toBe('idle')
    emitLog?.({ type: 'log', message: 'late secret session-secret-value' })
    expect(store.streamLogs).toEqual([])
    await task
    expect(store.status).toBe('idle')
    const serialized = JSON.stringify(store.$state)
    expect(serialized).not.toContain('session-secret-value')
    expect(serialized).not.toContain('last-form-secret')
  })

  it('leaves a replacement task running when a cancelled task settles late', async () => {
    let finishFirst!: (result: { container_id: string }) => void
    let finishSecond!: (result: { container_id: string }) => void
    vi.spyOn(containerApi, 'createStream')
      .mockImplementationOnce(() => new Promise(resolve => { finishFirst = resolve }))
      .mockImplementationOnce(() => new Promise(resolve => { finishSecond = resolve }))
    const store = useContainerCreateStore()
    const first = store.start(form, payload)
    store.cancel()
    const second = store.start(form, payload)
    finishFirst({ container_id: 'old' })
    await first

    expect(store.loading).toBe(true)
    expect(toast.success).not.toHaveBeenCalled()
    finishSecond({ container_id: 'new' })
    await second
    expect(store.status).toBe('success')
    expect(toast.success).toHaveBeenCalledTimes(1)
  })

})
