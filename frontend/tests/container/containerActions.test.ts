import { afterEach, expect, it, vi } from 'vitest'
import { createPinia } from 'pinia'
import { DOMWrapper, enableAutoUnmount, flushPromises, mount } from '@vue/test-utils'
import Containers from '@/features/container/Containers.vue'
import ContainerActions from '@/features/container/components/ContainerActions.vue'
import { containerApi } from '@/features/container/api'
import { useContainerStore } from '@/features/container/store'
import { useI18n } from '@/composables/useI18n'
import { useConfirm } from '@/composables/useConfirm'
import type { ContainerInfo } from '@/features/container/types'

const toast = vi.hoisted(() => ({ success: vi.fn() }))
vi.mock('@/composables/useToast', () => ({ useToast: () => toast, toast }))
vi.mock('@xterm/xterm', () => ({ Terminal: vi.fn() }))
vi.mock('@/router', () => ({ default: {} }))
vi.mock('vue-router', () => ({ useRoute: () => ({ query: {} }), useRouter: () => ({}) }))

const row = (id: string): ContainerInfo => ({
  id, name: id, image: 'nginx', state: 'exited', status: '', ports: '', memory: '', created: '',
})

enableAutoUnmount(afterEach)
afterEach(() => {
  vi.restoreAllMocks()
  vi.clearAllMocks()
})

it('skips duplicate actions without a success toast and lets another row complete', async () => {
  const pinia = createPinia()
  vi.spyOn(containerApi, 'list').mockResolvedValue([row('a'), row('b')])
  let finishA!: () => void
  const action = vi.spyOn(containerApi, 'action')
    .mockImplementationOnce(() => new Promise(resolve => { finishA = resolve }))
    .mockResolvedValueOnce()
  const page = mount(Containers, {
    shallow: true,
    global: { plugins: [pinia], renderStubDefaultSlot: true },
  })
  await flushPromises()
  const [actionsA, actionsB] = page.findAllComponents(ContainerActions)
  actionsA!.vm.$emit('action', 'a', 'restart')
  actionsA!.vm.$emit('action', 'a', 'restart')
  await flushPromises()
  expect(action).toHaveBeenCalledTimes(1)
  expect(toast.success).not.toHaveBeenCalled()

  actionsB!.vm.$emit('action', 'b', 'start')
  await flushPromises()
  expect(action.mock.calls.map(([id]) => id)).toEqual(['a', 'b'])
  expect(toast.success).toHaveBeenCalledTimes(1)
  finishA()
  await flushPromises()
  expect(toast.success).toHaveBeenCalledTimes(2)
})

it('disables real mobile menu items and desktop controls only for the busy row', async () => {
  const pinia = createPinia()
  const store = useContainerStore(pinia)
  let finish!: () => void
  vi.spyOn(containerApi, 'action').mockImplementationOnce(() => new Promise(resolve => { finish = resolve }))
  vi.spyOn(containerApi, 'list').mockResolvedValue([])
  const pending = store.performAction('a', 'restart')
  const desktop = mount(ContainerActions, { props: { container: row('a') }, global: { plugins: [pinia] } })
  expect(desktop.findAll('button').every(button => button.element.disabled)).toBe(true)

  const mobile = mount(ContainerActions, {
    props: { container: row('a'), compact: true }, global: { plugins: [pinia] }, attachTo: document.body,
  })
  await mobile.get('button').trigger('keydown', { key: 'Enter' })
  await flushPromises()
  const menu = new DOMWrapper(document.querySelector('[role="menu"]')!)
  const items = menu.findAll('[role="menuitem"]')
  expect(items.length).toBeGreaterThan(0)
  expect(items.every(item => item.attributes('aria-disabled') === 'true')).toBe(true)

  await mobile.setProps({ container: row('b') })
  expect(menu.findAll('[role="menuitem"]').every(item => item.attributes('aria-disabled') !== 'true')).toBe(true)
  finish()
  await expect(pending).resolves.toBe(true)
})


it('shows the target node name and short ID when confirming removal from the overview', async () => {
  const { t } = useI18n()
  const { pending, handleResult } = useConfirm()
  const container = { ...row('a1b2c3d4e5f6'), name: 'web' }
  const wrapper = mount(ContainerActions, {
    props: { container, compact: true, nodeId: 'worker-1', nodeName: 'Edge Node' },
    global: { plugins: [createPinia()] }, attachTo: document.body,
  })
  await wrapper.get('button').trigger('keydown', { key: 'Enter' })
  await flushPromises()
  const menu = new DOMWrapper(document.querySelector('[role="menu"]')!)
  const remove = menu.findAll('[role="menuitem"]').find(item => item.text().includes(t('common.delete')))!
  await remove.trigger('click')
  await flushPromises()
  expect(pending.value?.description).toBe(t('container.confirmRemoveTarget', {
    node: 'Edge Node', name: 'web', id: 'a1b2c3d4e5f6',
  }))
  handleResult(false)
  await flushPromises()
})
