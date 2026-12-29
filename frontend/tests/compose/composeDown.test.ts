import { afterEach, beforeEach, expect, it, vi } from 'vitest'
import { createPinia } from 'pinia'
import { enableAutoUnmount, flushPromises, mount } from '@vue/test-utils'
import Compose from '@/features/compose/Compose.vue'
import { composeApi } from '@/features/compose/api'
import { useComposeStore } from '@/features/compose/store'
import { useConfirm } from '@/composables/useConfirm'
import { setTargetNodeId } from '@/features/node/targetNode'
import i18n from '@/locales'

vi.mock('@/router', () => ({ default: {} }))
vi.mock('vue-router', () => ({
  useRoute: () => ({ query: {} }),
  useRouter: () => ({ replace: vi.fn() }),
}))

vi.mock('@/features/compose/api', async (importOriginal) => {
  const actual = await importOriginal<typeof import('@/features/compose/api')>()
  return {
    ...actual,
    composeApi: { ...actual.composeApi, list: vi.fn() },
  }
})

const project = { name: 'demo', status: 'running' as const, containers: [] }

enableAutoUnmount(afterEach)

beforeEach(() => {
  vi.clearAllMocks()
  setTargetNodeId('')
  i18n.global.locale.value = 'en-US'
  vi.mocked(composeApi.list).mockResolvedValue([project])
})

afterEach(() => {
  vi.restoreAllMocks()
  setTargetNodeId('')
})

it('confirms down with project and node before cancelling or executing', async () => {
  const pinia = createPinia()
  const wrapper = mount(Compose, { global: { plugins: [pinia] } })
  await flushPromises()

  const store = useComposeStore(pinia)
  const execute = vi.spyOn(store, 'executeAction').mockResolvedValue(undefined)
  store.selectedProject = 'demo'
  await flushPromises()

  const { pending, handleResult } = useConfirm()
  const down = wrapper.findAll('button').find(
    (button) => button.text().trim() === i18n.global.t('compose.down'),
  )
  expect(down).toBeDefined()
  expect(down!.attributes('disabled')).toBeUndefined()

  await down!.trigger('click')
  await flushPromises()

  expect(pending.value).toMatchObject({
    title: i18n.global.t('common.warning'),
    description: i18n.global.t('compose.confirmDown', {
      name: 'demo',
      node: i18n.global.t('node.master'),
    }),
    confirmText: i18n.global.t('compose.down'),
    cancelText: i18n.global.t('common.cancel'),
    destructive: true,
  })
  expect(execute).not.toHaveBeenCalled()

  handleResult(false)
  await flushPromises()
  expect(execute).not.toHaveBeenCalled()

  await down!.trigger('click')
  await flushPromises()
  expect(pending.value).not.toBeNull()

  handleResult(true)
  await flushPromises()
  expect(execute).toHaveBeenCalledOnce()
  expect(execute).toHaveBeenCalledWith('demo', 'down')
})
