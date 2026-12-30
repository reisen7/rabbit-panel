import { afterEach, expect, it, vi } from 'vitest'
import { enableAutoUnmount, flushPromises, mount } from '@vue/test-utils'
import DockerRunDialog from '@/features/container/components/DockerRunDialog.vue'
import { containerApi } from '@/features/container/api'
import { setTargetNodeId } from '@/features/node/targetNode'

vi.mock('@/router', () => ({ default: {} }))
enableAutoUnmount(afterEach)
afterEach(() => {
  vi.restoreAllMocks()
  vi.unstubAllGlobals()
  setTargetNodeId('')
})

async function openWorkerDialog() {
  setTargetNodeId('worker-a')
  const slot = { template: '<div><slot /></div>' }
  const wrapper = mount(DockerRunDialog, {
    props: { visible: true, nodeId: 'worker-a' },
    global: { stubs: { Dialog: slot, DialogContent: slot, DialogHeader: slot, DialogTitle: slot, DialogFooter: slot } },
  })
  await wrapper.get('textarea').setValue('docker run nginx')
  return wrapper
}

it('closes and rejects a stale submit even before the parent renders the Worker fallback', async () => {
  const run = vi.spyOn(containerApi, 'createRawStream').mockResolvedValue()
  const wrapper = await openWorkerDialog()
  setTargetNodeId('')
  await wrapper.findAll('button').at(-1)!.trigger('click')
  expect(wrapper.emitted('update:visible')).toContainEqual([false])
  expect(run).not.toHaveBeenCalled()
})

it('passes the frozen Worker through to fetch and keeps a running stream open across fallback', async () => {
  let finish!: (response: Response) => void
  const fetch = vi.fn(() => new Promise<Response>(resolve => { finish = resolve }))
  vi.stubGlobal('fetch', fetch)
  const wrapper = await openWorkerDialog()
  await wrapper.findAll('button').at(-1)!.trigger('click')
  setTargetNodeId('')
  await flushPromises()
  expect(wrapper.emitted('update:visible')).toBeUndefined()
  expect(fetch).toHaveBeenCalledWith('/api/containers/run/raw', expect.objectContaining({
    headers: expect.objectContaining({ 'X-Target-Node': 'worker-a' }),
  }))
  finish(new Response(null, { status: 204 }))
  await flushPromises()
  expect(wrapper.emitted('update:visible')).toContainEqual([false])
})

it('uses the explicit Worker even when Master is currently selected', async () => {
  const fetch = vi.fn().mockResolvedValue(new Response(null, { status: 204 }))
  vi.stubGlobal('fetch', fetch)
  setTargetNodeId('')
  await containerApi.createRawStream('docker run nginx', vi.fn(), new AbortController().signal, 'worker-a')
  expect(fetch.mock.calls[0]![1].headers['X-Target-Node']).toBe('worker-a')
})
