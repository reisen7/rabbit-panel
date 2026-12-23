import { afterEach, beforeEach, expect, it, vi } from 'vitest'
import { createPinia, setActivePinia } from 'pinia'
import ComposeActions from '@/features/compose/components/ComposeActions.vue'
import { flushPromises, mount } from '@vue/test-utils'
import { useComposeStore } from '@/features/compose/store'
import { runComposeAction } from '@/features/compose/action'
import { setTargetNodeId } from '@/features/node/targetNode'
import request, { handleUnauthorized } from '@/utils/request'

vi.mock('@/utils/request', () => ({ default: { get: vi.fn(), post: vi.fn() }, handleUnauthorized: vi.fn() }))
beforeEach(() => {
  setActivePinia(createPinia())
  vi.mocked(request.get).mockResolvedValue({ data: { name: 'app', status: 'running' } })
})
afterEach(() => { setTargetNodeId(''); vi.resetAllMocks(); vi.unstubAllGlobals() })

it.each([
  ['event: log\ndata: starting\n\n', 200, 'unknown'],
  ['event: done\ndata: success\n\nevent: done\ndata: failed\n\n', 200, 'success'],
  ['event: error\ndata: bad config\n\n', 200, 'failed'],
  ['event: done\ndata: failed\n\n', 200, 'failed'],
  ['gateway timeout', 524, 'unknown'],
  ['bad request', 400, 'failed'],
  ['expired', 401, null],
] as const)('settles a Compose stream %s (HTTP %i) once', async (body, status, result) => {
  vi.stubGlobal('fetch', vi.fn().mockResolvedValue(new Response(body, { status })))
  const store = useComposeStore()
  store.selectedProject = 'app'
  store.executeAction('app', 'up')
  store.executeAction('app', 'up')
  await flushPromises()
  expect(fetch).toHaveBeenCalledOnce()
  expect(store.actionLoading).toBe(false)
  expect(store.actionResult).toBe(result)
  expect(handleUnauthorized).toHaveBeenCalledTimes(status === 401 ? 1 : 0)
  if (body.includes('bad config')) expect(store.actionOutput).toContain('bad config')
  if (status === 524) expect(store.actionOutput).not.toContain(body)
})

function openStream() {
  let stream!: ReadableStreamDefaultController<Uint8Array>
  const cancel = vi.fn()
  const body = new ReadableStream<Uint8Array>({ start(controller) { stream = controller }, cancel })
  vi.stubGlobal('fetch', vi.fn().mockResolvedValue(new Response(body)))
  return {
    cancel,
    send: (event: string, data: string) =>
      stream.enqueue(new TextEncoder().encode('event: ' + event + '\ndata: ' + data + '\n\n')),
  }
}

it('detaches on switch without interrupting the old deployment or updating the new node', async () => {
  const { cancel, send } = openStream()
  const store = useComposeStore()
  store.selectedProject = 'app'
  const pending = store.executeAction('app', 'pull')
  await flushPromises()
  setTargetNodeId('edge')
  store.prepareNodeSwitch()
  store.selectedProject = 'app'
  await flushPromises()
  expect(cancel).not.toHaveBeenCalled()
  expect(store.actionLoading).toBe(false)
  send('log', 'old node')
  send('done', 'success')
  await pending
  expect(cancel).toHaveBeenCalledOnce()
  expect(store.actionOutput).toBe('')
  expect(store.actionResult).toBeNull()
  expect(request.get).not.toHaveBeenCalled()
})

it('reattaches to a running task on return and refuses duplicate actions', async () => {
  const { send } = openStream()
  const store = useComposeStore()
  store.selectedProject = 'app'
  const pending = store.executeAction('app', 'up')
  setTargetNodeId('edge')
  store.prepareNodeSwitch()
  store.selectedProject = 'app'
  send('log', 'progress')
  await flushPromises()
  expect(store.actionOutput).toBe('')
  setTargetNodeId('')
  store.prepareNodeSwitch()
  store.selectedProject = 'app'
  expect(store.actionLoading).toBe(true)
  expect(store.actionOutput).toContain('progress')
  await store.executeAction('app', 'up')
  expect(fetch).toHaveBeenCalledOnce()
  send('done', 'success')
  await pending
  expect(store.actionResult).toBe('success')
  expect(store.actionLoading).toBe(false)
  expect(request.get).toHaveBeenCalledOnce()
})

it('blocks saving and deletion during execution but permits saving once finished', async () => {
  const { send } = openStream()
  const store = useComposeStore()
  store.selectedProject = 'app'
  vi.mocked(request.post).mockResolvedValue({ data: { status: 'success' } })
  const pending = store.executeAction('app', 'restart')
  expect(await store.saveFileContent('app', 'draft')).toBe(false)
  expect(await store.deleteProject('app')).toBe(false)
  expect(request.post).not.toHaveBeenCalled()
  send('done', 'success')
  await pending
  expect(await store.saveFileContent('app', 'draft')).toBe(true)
})

it('shows elapsed time only while running and replaces it with an unconfirmed result', async () => {
  vi.useFakeTimers()
  const wrapper = mount(ComposeActions, {props: {projectName:'app', output:'', loading:true}})
  try {
    await wrapper.setProps({ startedAt: Date.now() - 2000 })
    expect(wrapper.text()).toContain('2 s')
    await vi.advanceTimersByTimeAsync(1000)
    expect(wrapper.text()).toContain('3 s')
    await wrapper.setProps({loading:false, result:'unknown'})
    expect(wrapper.get('[role="status"]').text()).toMatch(/unknown|未知/i)
    expect(wrapper.text()).not.toContain('3 s')
  } finally {
    wrapper.unmount()
    vi.useRealTimers()
  }
})

it('recovers after a gateway restart and refreshes output and project status', async () => {
  vi.useFakeTimers()
  try {
    setTargetNodeId('edge')
    let statusCalls = 0
    vi.mocked(request.get).mockImplementation(async (url: string) => {
      if (url === '/compose/action/status') {
        statusCalls++
        if (statusCalls === 1) throw { isAxiosError: true, response: { status: 502 } }
        if (statusCalls === 2) throw new Error('Network Error')
        if (statusCalls === 3) {
          return {
            data: {
              task_id: 'task-1', project: 'app', action: 'up', status: 'running',
              output: 'Step 1\n',
            },
          }
        }
        return {
          data: {
            task_id: 'task-1', project: 'app', action: 'up', status: 'success',
            output: 'Step 1\nContainer caddy Started\n',
          },
        }
      }
      return { data: { name: 'app', status: 'running' } }
    })
    vi.stubGlobal('fetch', vi.fn().mockResolvedValue(new Response(
      'event: task\ndata: task-1\n\nevent: log\ndata: Step 1\n\n',
      { status: 200 },
    )))
    const store = useComposeStore()
    store.selectedProject = 'app'
    const pending = store.executeAction('app', 'up')
    await vi.advanceTimersByTimeAsync(0)
    expect(store.actionLoading).toBe(true)
    expect(statusCalls).toBe(1)
    expect(store.actionOutput).toMatch(/连接暂时中断|Connection interrupted/)
    await vi.advanceTimersByTimeAsync(1500)
    expect(statusCalls).toBe(2)
    await vi.advanceTimersByTimeAsync(1500)
    expect(statusCalls).toBe(3)
    await vi.advanceTimersByTimeAsync(1500)
    await pending
    expect(statusCalls).toBe(4)
    expect(store.actionResult).toBe('success')
    expect(store.actionLoading).toBe(false)
    expect(store.actionOutput).toBe('Step 1\nContainer caddy Started\n')
    const statusCall = vi.mocked(request.get).mock.calls.find(([url]) => url === '/compose/status')
    expect(statusCall).toBeTruthy()
    const actionStatusCalls = vi.mocked(request.get).mock.calls.filter(([url]) => url === '/compose/action/status')
    expect(actionStatusCalls).toHaveLength(4)
    for (const [, config] of actionStatusCalls) {
      expect(config).toMatchObject({
        params: { project: 'app' },
        suppressErrorMessage: true,
        headers: { 'X-Target-Node': 'edge' },
      })
    }
  } finally {
    vi.useRealTimers()
  }
})

it('restores failed status and appends a missing backend error after disconnect', async () => {
  vi.useFakeTimers()
  try {
    vi.mocked(request.get).mockImplementation(async (url: string) => {
      if (url === '/compose/action/status') {
        return {
          data: {
            task_id: 'task-fail', project: 'app', action: 'restart', status: 'failed',
            output: 'partial line\n', error: 'compose up failed',
          },
        }
      }
      return { data: { name: 'app', status: 'stopped' } }
    })
    vi.stubGlobal('fetch', vi.fn().mockResolvedValue(new Response(
      'event: task\ndata: task-fail\n\nevent: log\ndata: partial line\n\n',
      { status: 200 },
    )))
    const store = useComposeStore()
    store.selectedProject = 'app'
    const pending = store.executeAction('app', 'restart')
    await vi.advanceTimersByTimeAsync(0)
    await pending
    expect(store.actionResult).toBe('failed')
    expect(store.actionOutput).toBe('partial line\ncompose up failed\n')
  } finally {
    vi.useRealTimers()
  }
})

it('stops polling and degrades to unknown when the status endpoint is 404', async () => {
  vi.useFakeTimers()
  try {
    let statusCalls = 0
    vi.mocked(request.get).mockImplementation(async (url: string) => {
      if (url === '/compose/action/status') {
        statusCalls++
        throw { isAxiosError: true, response: { status: 404 } }
      }
      return { data: { name: 'app', status: 'running' } }
    })
    vi.stubGlobal('fetch', vi.fn().mockResolvedValue(new Response(
      'event: log\ndata: starting\n\n',
      { status: 200 },
    )))
    const store = useComposeStore()
    store.selectedProject = 'app'
    const pending = store.executeAction('app', 'up')
    await vi.advanceTimersByTimeAsync(0)
    await pending
    expect(store.actionResult).toBe('unknown')
    expect(statusCalls).toBe(1)
    await vi.advanceTimersByTimeAsync(10_000)
    expect(statusCalls).toBe(1)
  } finally {
    vi.useRealTimers()
  }
})

it('handles unauthorized during recovery and stops polling', async () => {
  vi.useFakeTimers()
  try {
    let statusCalls = 0
    vi.mocked(request.get).mockImplementation(async (url: string) => {
      if (url === '/compose/action/status') {
        statusCalls++
        throw { isAxiosError: true, response: { status: 401 } }
      }
      return { data: { name: 'app', status: 'running' } }
    })
    vi.stubGlobal('fetch', vi.fn().mockResolvedValue(new Response(
      'event: task\ndata: task-1\n\n',
      { status: 200 },
    )))
    const store = useComposeStore()
    store.selectedProject = 'app'
    const pending = store.executeAction('app', 'pull')
    await vi.advanceTimersByTimeAsync(0)
    await pending
    expect(handleUnauthorized).toHaveBeenCalledTimes(1)
    expect(store.actionResult).toBeNull()
    expect(statusCalls).toBe(1)
    await vi.advanceTimersByTimeAsync(5_000)
    expect(statusCalls).toBe(1)
  } finally {
    vi.useRealTimers()
  }
})

it('reports a 409 conflict with the backend error detail', async () => {
  const message = '该项目正在执行 Compose 操作，请等待当前任务完成'
  vi.stubGlobal('fetch', vi.fn().mockResolvedValue(new Response(
    JSON.stringify({ error: message }),
    { status: 409, headers: { 'Content-Type': 'application/json' } },
  )))
  const store = useComposeStore()
  store.selectedProject = 'app'
  await store.executeAction('app', 'up')
  expect(store.actionResult).toBe('failed')
  expect(store.actionOutput).toBe(message + '\n')
  expect(store.actionOutput).not.toContain('{"error"')
  expect(vi.mocked(request.get).mock.calls.some(([url]) => url === '/compose/action/status')).toBe(false)
})

it('cancels recovery polling and clears its timer when aborted', async () => {
  vi.useFakeTimers()
  try {
    vi.mocked(request.get).mockRejectedValue({ response: { status: 503 } })
    vi.stubGlobal('fetch', vi.fn().mockResolvedValue(new Response(
      'event: task\ndata: task-abort\n\n',
      { status: 200 },
    )))
    const controller = new AbortController()
    const pending = runComposeAction('app', 'up', controller.signal, vi.fn(), {
      pollIntervalMs: 10,
      maxDisconnectedWaitMs: 100,
      maxRecoveryWaitMs: 1000,
    })
    await vi.advanceTimersByTimeAsync(0)
    expect(vi.mocked(request.get)).toHaveBeenCalledTimes(1)
    controller.abort()
    await expect(pending).resolves.toBeNull()
    await vi.advanceTimersByTimeAsync(1000)
    expect(vi.mocked(request.get)).toHaveBeenCalledTimes(1)
  } finally {
    vi.useRealTimers()
  }
})
