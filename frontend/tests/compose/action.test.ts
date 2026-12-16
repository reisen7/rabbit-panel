import { afterEach, beforeEach, expect, it, vi } from 'vitest'
import { createPinia, setActivePinia } from 'pinia'
import ComposeActions from '@/features/compose/components/ComposeActions.vue'
import { flushPromises, mount } from '@vue/test-utils'
import { useComposeStore } from '@/features/compose/store'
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
