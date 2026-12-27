import { afterEach, beforeEach, expect, it, vi } from 'vitest'
import { createPinia } from 'pinia'
import { enableAutoUnmount, flushPromises, mount } from '@vue/test-utils'
import Compose from '@/features/compose/Compose.vue'
import { composeApi } from '@/features/compose/api'
import { useComposeStore } from '@/features/compose/store'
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

const project = {
  name: 'demo',
  status: 'running' as const,
  containers: [
    { id: 'c1', name: 'demo-web-1', service: 'web', state: 'running', status: 'Up 3 minutes', ports: '8080:80' },
    { id: 'c2', name: 'demo-db-1', service: 'db', state: 'exited', status: 'Exited (0)', ports: '' },
  ],
}

enableAutoUnmount(afterEach)

beforeEach(() => {
  vi.clearAllMocks()
  i18n.global.locale.value = 'en-US'
  vi.mocked(composeApi.list).mockResolvedValue([project])
})

it('renders container count, sticky header, inner scroll class and collapsible toggle', async () => {
  const pinia = createPinia()
  const wrapper = mount(Compose, { global: { plugins: [pinia] } })
  await flushPromises()

  const store = useComposeStore(pinia)
  store.selectedProject = 'demo'
  await flushPromises()

  const toggle = wrapper.get('button[aria-expanded]')
  const header = toggle.element.parentElement!
  const countBadge = header.querySelector('[data-slot="badge"]')
  expect(countBadge?.textContent?.trim()).toBe('2')
  expect(toggle.attributes('aria-expanded')).toBe('true')
  expect(toggle.attributes('aria-label')).toBe('Collapse containers')
  expect(toggle.attributes('title')).toBe('Collapse containers')

  const tableHeader = wrapper.get('[data-slot="table-header"]')
  expect(tableHeader.classes()).toEqual(expect.arrayContaining(['sticky', 'top-0', 'z-10', 'bg-card']))

  const scroll = wrapper.get('[data-slot="table-container"]').element.parentElement!
  expect(scroll.className).toContain('[&_[data-slot=table-container]]:max-h-[200px]')
  expect(scroll.className).not.toContain('overflow-auto')
  expect((scroll as HTMLElement).style.display).not.toBe('none')

  await toggle.trigger('click')
  expect(toggle.attributes('aria-expanded')).toBe('false')
  expect(toggle.attributes('aria-label')).toBe('Expand containers')
  expect(toggle.attributes('title')).toBe('Expand containers')
  expect((scroll as HTMLElement).style.display).toBe('none')

  await toggle.trigger('click')
  expect(toggle.attributes('aria-expanded')).toBe('true')
  expect((scroll as HTMLElement).style.display).not.toBe('none')
})
