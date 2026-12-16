import { afterEach, describe, expect, it, vi } from 'vitest'
import { DOMWrapper, enableAutoUnmount, flushPromises, mount } from '@vue/test-utils'
import request from '@/utils/request'
import { imageApi } from '@/features/image/api'
import BuildImageDialog from '@/features/image/components/BuildImageDialog.vue'

const toast = vi.hoisted(() => ({ success: vi.fn(), error: vi.fn() }))
vi.mock('@/composables/useToast', () => ({ useToast: () => toast }))
vi.mock('@/utils/request', () => ({ default: { post: vi.fn() }, handleUnauthorized: vi.fn() }))

enableAutoUnmount(afterEach)
afterEach(() => {
  vi.unstubAllGlobals()
  vi.clearAllMocks()
})

async function startBuild(response: Response) {
  vi.stubGlobal('fetch', vi.fn().mockResolvedValue(response))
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
    ['missing result', () => sse({ type: 'start' }), ''],
    ['empty response', () => sse(), ''],
    ['malformed result', () => new Response('data: {bad\n\n'), ''],
    ['HTTP failure', () => new Response('no builder', { status: 500 }), 'no builder'],
  ] as const)('does not emit built for %s', async (_, response, detail) => {
    const { wrapper, dialog } = await startBuild(response())
    expect(wrapper.emitted('built')).toBeUndefined()
    expect(toast.success).not.toHaveBeenCalled()
    expect(toast.error).toHaveBeenCalledOnce()
    if (detail) expect(dialog.text()).toContain(detail)
  })

  it('never reports success when unmount cancels an unfinished stream', async () => {
    const { wrapper } = await startBuild(new Response(new ReadableStream()))
    wrapper.unmount()
    await flushPromises()
    expect(toast.success).not.toHaveBeenCalled()
    expect(toast.error).not.toHaveBeenCalled()
  })
})

it('requires an explicit confirmation before reporting a successful image pull', async () => {
  vi.mocked(request.post).mockResolvedValueOnce({ data: 'not a confirmation' })
    .mockResolvedValueOnce({ data: { status: 'success' } })
  await expect(imageApi.pull('app')).rejects.toThrow()
  await expect(imageApi.pull('app')).resolves.toBeUndefined()
})
