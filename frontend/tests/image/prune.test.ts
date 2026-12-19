import { afterEach, describe, expect, it, vi } from 'vitest'
import { createPinia, setActivePinia } from 'pinia'
import { DOMWrapper, enableAutoUnmount, flushPromises, mount } from '@vue/test-utils'
import PruneImageDialog from '@/features/image/components/PruneImageDialog.vue'
import { useImageStore } from '@/features/image/store'
import { imageApi } from '@/features/image/api'
import { useNetworkStore } from '@/features/network/store'
import { networkApi } from '@/features/network/api'
import { useContainerStore } from '@/features/container/store'
import { containerApi } from '@/features/container/api'
import { useI18n } from '@/composables/useI18n'

vi.mock('@/features/image/api', () => ({ imageApi: { list: vi.fn(), prune: vi.fn(), remove: vi.fn() } }))
vi.mock('@/features/network/api', () => ({ networkApi: { list: vi.fn(), prune: vi.fn(), remove: vi.fn(), create: vi.fn(), inspect: vi.fn() } }))
vi.mock('@/features/container/api', () => ({ containerApi: { list: vi.fn(), prune: vi.fn(), action: vi.fn() } }))

const { t } = useI18n()
enableAutoUnmount(afterEach)
afterEach(() => vi.resetAllMocks())

describe('resource prune', () => {
  it('defaults image prune to dangling images and exposes unused tagged opt-in', async () => {
    const wrapper = mount(PruneImageDialog, {
      props: {
        nodeName: 'worker-1',
        preview: { danglingCount: 2, unusedTaggedImages: ['nginx:old'] },
        busy: false,
      },
      attachTo: document.body,
    })
    await flushPromises()
    const dialog = new DOMWrapper(document.querySelector('[role="dialog"]')!)
    expect(dialog.text()).toContain(t('image.pruneEstimate', { count: 2 }))
    expect(dialog.text()).not.toContain(t('image.pruneMultiTagWarning'))
    const confirmBtn = () => dialog.findAll('button').find(b => b.text() === t('image.pruneAction'))!
    await confirmBtn().trigger('click')
    expect(wrapper.emitted('confirm')?.[0]).toEqual([{ includeUnused: false }])

    await dialog.get('[role="checkbox"]').trigger('click')
    await flushPromises()
    expect(dialog.text()).toContain('nginx:old')
    expect(dialog.text()).toContain(t('image.pruneMultiTagWarning'))
    expect(dialog.text()).toContain(t('image.pruneEstimate', { count: 3 }))
    await confirmBtn().trigger('click')
    expect(wrapper.emitted('confirm')?.[1]).toEqual([{ includeUnused: true }])
  })

  it('computes prune previews across image, network, and container stores and drops stale completions on node switch', async () => {
    setActivePinia(createPinia())
    const images = useImageStore()
    images.images = [
      { id: '1', name: '<none>', tag: '<none>', size: '10 MB', created: '', in_use: false, used_by: [], used_by_count: 0 },
      { id: '2', name: 'nginx', tag: 'old', size: '20 MB', created: '', in_use: false, used_by: [], used_by_count: 0 },
      { id: '3', name: 'redis', tag: '7', size: '30 MB', created: '', in_use: true, used_by: ['c1'], used_by_count: 1 },
    ]
    expect(images.prunePreview).toEqual({ danglingCount: 1, unusedTaggedImages: ['nginx:old'] })
    expect(images.unusedCount).toBe(2)

    const networks = useNetworkStore()
    networks.networks = [
      { id: 'n1', name: 'bridge', driver: 'bridge', scope: 'local', ipam: '', containers: [], container_count: 0, in_use: false, internal: false, created: '' },
      { id: 'n2', name: 'old-net', driver: 'bridge', scope: 'local', ipam: '', containers: [], container_count: 0, in_use: false, internal: false, created: '' },
      { id: 'n3', name: 'busy-net', driver: 'bridge', scope: 'local', ipam: '', containers: ['c1'], container_count: 1, in_use: true, internal: false, created: '' },
    ]
    expect(networks.unusedCount).toBe(1)

    const containers = useContainerStore()
    containers.containers = [
      { id: 'c1', name: 'web', image: 'nginx', status: 'Up', ports: '', memory: '', created: '', state: 'running' },
      { id: 'c2', name: 'paused', image: 'nginx', status: 'Paused', ports: '', memory: '', created: '', state: 'paused' },
      { id: 'c3', name: 'old', image: 'alpine', status: 'Exited', ports: '', memory: '', created: '', state: 'exited' },
      { id: 'c4', name: 'init', image: 'alpine', status: 'Created', ports: '', memory: '', created: '', state: 'created' },
    ]
    containers.containers.push({ ...containers.containers[3]!, id: 'c5', state: 'dead' })
    expect(containers.stoppedCount).toBe(3)

    let finish!: (v: { imagesDeleted: string[]; spaceReclaimed: number }) => void
    vi.mocked(imageApi.prune).mockImplementationOnce(() => new Promise(r => { finish = r }))
    const pending = images.pruneImages({ includeUnused: false })
    images.prepareNodeSwitch()
    finish({ imagesDeleted: ['sha256:abc'], spaceReclaimed: 1024 })
    expect(await pending).toBeNull()
    expect(imageApi.list).not.toHaveBeenCalled()
    expect(networkApi.prune).not.toHaveBeenCalled()
    expect(containerApi.prune).not.toHaveBeenCalled()
  })
})
