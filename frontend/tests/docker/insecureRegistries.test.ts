import { afterEach, expect, it, vi } from 'vitest'
import { enableAutoUnmount, flushPromises, mount } from '@vue/test-utils'
import { createPinia } from 'pinia'
import DockerConfig from '@/features/docker/DockerConfig.vue'
import { useDockerConfigStore } from '@/features/docker/store'
import { registryApi } from '@/features/registry/api'
import { useI18n } from '@/composables/useI18n'

enableAutoUnmount(afterEach)
afterEach(() => vi.restoreAllMocks())

function mountDockerConfig(insecureRegistries: string[] = []) {
  const pinia = createPinia()
  const store = useDockerConfigStore(pinia)
  store.config = {
    registryMirrors: [],
    insecureRegistries,
    ipv6: false,
    logDriver: 'json-file',
    logOpts: {},
    iptables: true,
    liveRestore: false,
    cgroupDriver: 'cgroupfs',
  }
  vi.spyOn(store, 'fetchConfig').mockResolvedValue()
  vi.spyOn(registryApi, 'list').mockResolvedValue([])
  return mount(DockerConfig, { attachTo: document.body, global: { plugins: [pinia] } })
}

it('shows a non-selectable hint when no registry addresses are available', async () => {
  const wrapper = mountDockerConfig()
  await flushPromises()
  const { t } = useI18n()
  const addAddress = wrapper.findAll('button').find(button => button.text() === t('dockerConfig.addRegistry'))
  expect(addAddress).toBeDefined()
  await addAddress!.trigger('click')
  await wrapper.get('[role="combobox"]').trigger('keydown', { key: 'ArrowDown' })

  const listbox = document.body.querySelector('[data-slot="select-content"][role="listbox"]')
  expect(listbox?.textContent).toContain(t('dockerConfig.noRegistries'))
  expect(listbox?.querySelector('[role="option"]')).toBeNull()
})

it('keeps an already configured host available and removable when the registry list is empty', async () => {
  const host = 'registry.example.test:5000'
  const wrapper = mountDockerConfig([host])
  await flushPromises()
  const trigger = wrapper.get('[role="combobox"]')
  expect(trigger.text()).toBe(host)
  await trigger.trigger('keydown', { key: 'ArrowDown' })

  const listbox = document.body.querySelector('[data-slot="select-content"][role="listbox"]')
  const option = listbox?.querySelector('[role="option"]')
  expect(option?.textContent?.trim()).toBe(host)
  expect(option?.hasAttribute('data-disabled')).toBe(false)

  listbox?.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape', bubbles: true }))
  const removeHost = `button[aria-label="${useI18n().t('common.delete')}"]`
  await wrapper.get(removeHost).trigger('click')
  expect(wrapper.find(removeHost).exists()).toBe(false)
  expect(wrapper.findAll('[role="combobox"]').map(button => button.text())).not.toContain(host)
})
