import { afterEach, describe, expect, it, vi } from 'vitest'
import { DOMWrapper, enableAutoUnmount, flushPromises, mount } from '@vue/test-utils'
import request, { handleUnauthorized } from '@/utils/request'
import { imageApi } from '@/features/image/api'
import BuildImageDialog from '@/features/image/components/BuildImageDialog.vue'

const toast = vi.hoisted(() => ({ success: vi.fn(), warning: vi.fn(), error: vi.fn() }))
vi.mock('@/composables/useToast', () => ({ useToast: () => toast }))
vi.mock('@/utils/request', () => ({ default: { post: vi.fn() }, handleUnauthorized: vi.fn() }))

enableAutoUnmount(afterEach)
afterEach(() => {
  vi.unstubAllGlobals()
  vi.clearAllMocks()
  vi.mocked(request.post).mockReset()
})

async function startBuild(response: Response | Error) {
  const fetch = vi.fn()
  if (response instanceof Error) fetch.mockRejectedValue(response)
  else fetch.mockResolvedValue(response)
  vi.stubGlobal('fetch', fetch)
  const wrapper = mount(BuildImageDialog, { props: { visible: true }, attachTo: document.body })
  await flushPromises()
  const dialog = new DOMWrapper(document.querySelector<HTMLElement>('[role="dialog"]')!)
  await dialog.get('#build-img-name').setValue('example')
  await dialog.get('#build-dockerfile').setValue('FROM scratch')
  const buttons = dialog.findAll('button')
  const submit = buttons.find(b => /^(构建镜像|构建|Build Image|Build image|Build)$/i.test(b.text()))!
  await submit.trigger('click')
  await flushPromises()
  return { wrapper, dialog }
}

function sse(...messages: unknown[]) {
  return new Response(messages.map(message => 'data: ' + JSON.stringify(message) + '\n\n').join(''))
}

describe('image build result', () => {
  it('only reports success once when the server confirms the build', async () => {
    const { wrapper, dialog } = await startBuild(sse({ type: 'log', message: 'step' }, { type: 'success' }))
    expect(dialog.text()).toContain('step')
    expect(wrapper.emitted('built')).toHaveLength(1)
    expect(toast.success).toHaveBeenCalledOnce()
    expect(toast.error).not.toHaveBeenCalled()
  })

  it.each([
    ['server error', () => sse({ type: 'error', message: 'build failed' }), 'build failed'],
    ['legacy error', () => sse({ error: 'bad layer' }), 'bad layer'],
    ['HTTP failure', () => new Response('no builder', { status: 500 }), 'no builder'],
  ] as const)('does not emit built for %s', async (_, response, detail) => {
    const { wrapper, dialog } = await startBuild(response())
    expect(wrapper.emitted('built')).toBeUndefined()
    expect(toast.success).not.toHaveBeenCalled()
    expect(toast.error).toHaveBeenCalledOnce()
    if (detail) expect(dialog.text()).toContain(detail)
  })

  it('leaves the expired session notification to the global handler', async () => {
    const { wrapper } = await startBuild(new Response('expired', { status: 401 }))
    expect(handleUnauthorized).toHaveBeenCalledOnce()
    expect(wrapper.emitted('built')).toBeUndefined()
    expect(toast.success).not.toHaveBeenCalled()
    expect(toast.error).not.toHaveBeenCalled()
    expect(toast.warning).not.toHaveBeenCalled()
  })

  it.each([
    ['lost HTTP response', () => new TypeError('Failed to fetch')],
    ['missing result', () => sse({ type: 'start' })],
    ['empty response', () => new Response(null)],
    ['malformed result', () => new Response('data: {bad\n\n')],
    ['disconnected', () => new Response(new ReadableStream({
      start(controller) { controller.error(new Error('disconnected')) },
    }))],
  ] as const)('shows an unknown result for %s', async (_, response) => {
    const { wrapper, dialog } = await startBuild(response())
    expect(wrapper.emitted('built')).toBeUndefined()
    expect(toast.success).not.toHaveBeenCalled()
    expect(toast.error).not.toHaveBeenCalled()
    expect(toast.warning).toHaveBeenCalledOnce()
    expect(dialog.text()).toContain(toast.warning.mock.calls[0][0])
  })

  it('stops at the first success even with a broken tail and no EOF', async () => {
    const cancel = vi.fn()
    const stream = new ReadableStream({
      start(controller) {
        controller.enqueue(new TextEncoder().encode('data: {"type":"success"}\n\ndata: {bad\n\n'))
      },
      cancel,
    })
    const { wrapper } = await startBuild(new Response(stream))
    expect(wrapper.emitted('built')).toHaveLength(1)
    expect(toast.success).toHaveBeenCalledOnce()
    expect(toast.error).not.toHaveBeenCalled()
    expect(toast.warning).not.toHaveBeenCalled()
    expect(cancel).toHaveBeenCalledOnce()
    expect(stream.locked).toBe(false)
  })

  it('keeps confirmation when the next read would fail', async () => {
    const stream = new ReadableStream({
      start(controller) {
        controller.enqueue(new TextEncoder().encode('data: {"type":"success"}\n\n'))
      },
      pull(controller) { controller.error(new Error('connection lost')) },
    }, { highWaterMark: 0 })
    const { wrapper } = await startBuild(new Response(stream))
    expect(wrapper.emitted('built')).toHaveLength(1)
    expect(toast.error).not.toHaveBeenCalled()
  })

  it('keeps the first terminal error even if a success follows', async () => {
    const { wrapper, dialog } = await startBuild(sse({ type: 'error', message: 'bad step' }, { type: 'success' }))
    expect(wrapper.emitted('built')).toBeUndefined()
    expect(dialog.text()).toContain('bad step')
    expect(toast.error).toHaveBeenCalledOnce()
    expect(toast.warning).not.toHaveBeenCalled()
  })

  it('never reports success when unmount cancels an unfinished stream', async () => {
    const { wrapper } = await startBuild(new Response(new ReadableStream()))
    wrapper.unmount()
    await flushPromises()
    expect(toast.warning).not.toHaveBeenCalled()
    expect(toast.success).not.toHaveBeenCalled()
    expect(toast.error).not.toHaveBeenCalled()
  })
})

it('requires an explicit confirmation before reporting a successful image pull', async () => {
  vi.mocked(request.post).mockResolvedValueOnce({ data: 'not a confirmation' })
    .mockResolvedValueOnce({ data: { status: 'success' } })
  await expect(imageApi.pull('app')).resolves.toBe('unknown')
  await expect(imageApi.pull('app')).resolves.toBe('success')
})

it('handles a suppressed pull 401 once without reporting a pull result', async () => {
  vi.mocked(request.post).mockRejectedValueOnce({ isAxiosError: true, response: { status: 401 } })
  await expect(imageApi.pull('app')).resolves.toBe('unauthorized')
  expect(handleUnauthorized).toHaveBeenCalledOnce()
})

it.each([
  { isAxiosError: true, response: { status: 502, data: { code: 'pull_unconfirmed' } } },
  { isAxiosError: true, code: 'ECONNABORTED' },
])('does not misreport an unconfirmed pull as a failure', async error => {
  vi.mocked(request.post).mockRejectedValueOnce(error)
  await expect(imageApi.pull('app')).resolves.toBe('unknown')
})

it('preserves a Docker pull failure', async () => {
  const error = { isAxiosError: true, response: { status: 500, data: { error: 'disk full' } } }
  vi.mocked(request.post).mockRejectedValueOnce(error)
  await expect(imageApi.pull('app')).rejects.toBe(error)
})
