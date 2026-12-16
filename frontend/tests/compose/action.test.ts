import { afterEach, beforeEach, expect, it, vi } from 'vitest'
import { createPinia, setActivePinia } from 'pinia'
import ComposeActions from '@/features/compose/components/ComposeActions.vue'
import { flushPromises, mount } from '@vue/test-utils'
import { useComposeStore } from '@/features/compose/store'
import request, { handleUnauthorized } from '@/utils/request'

vi.mock('@/utils/request', () => ({ default: { get: vi.fn() }, handleUnauthorized: vi.fn() }))
beforeEach(() => {
  setActivePinia(createPinia())
  vi.mocked(request.get).mockResolvedValue({ data: { name: 'app', status: 'running' } })
})
afterEach(() => { vi.resetAllMocks(); vi.unstubAllGlobals() })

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

it('ignores a late action after a node switch and releases the pending reader', async () => {
  const cancel = vi.fn()
  vi.stubGlobal('fetch', vi.fn().mockResolvedValue(new Response(new ReadableStream({ cancel }))))
  const store = useComposeStore()
  store.selectedProject = 'app'
  store.executeAction('app', 'pull')
  await flushPromises()
  store.prepareNodeSwitch()
  await flushPromises()
  expect(cancel).toHaveBeenCalledOnce()
  expect(store.actionLoading).toBe(false)
  expect(store.actionOutput).toBe('')
  expect(store.actionResult).toBeNull()
  expect(request.get).not.toHaveBeenCalled()
})

it('shows elapsed time only while running and replaces it with an unconfirmed result', async () => {
  vi.useFakeTimers()
  const wrapper = mount(ComposeActions, {props: {projectName:'app', output:'', loading:true}})
  try {
    await vi.advanceTimersByTimeAsync(3000)
    expect(wrapper.text()).toContain('3 s')
    await wrapper.setProps({loading:false, result:'unknown'})
    expect(wrapper.get('[role="status"]').text()).toMatch(/unknown|未知/i)
    expect(wrapper.text()).not.toContain('3 s')
  } finally {
    wrapper.unmount()
    vi.useRealTimers()
  }
})
