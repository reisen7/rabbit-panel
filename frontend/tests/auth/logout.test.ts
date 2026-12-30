import { afterEach, expect, it, vi } from 'vitest'
import { createPinia } from 'pinia'
import { AxiosError, type AxiosAdapter } from 'axios'
import { enableAutoUnmount, flushPromises, mount } from '@vue/test-utils'
import MainLayout from '@/layouts/MainLayout.vue'
import Nodes from '@/features/node/Nodes.vue'
import { useAuthStore } from '@/features/auth/store'
import { useNodesStore } from '@/features/node/store'
import { useContainerCreateStore } from '@/features/container/createStore'
import { nodesApi } from '@/features/node/api'
import request from '@/utils/request'

const mocks = vi.hoisted(() => ({ success: vi.fn(), error: vi.fn(), push: vi.fn() }))
vi.mock('@/composables/useToast', () => ({ useToast: () => mocks, toast: mocks }))
vi.mock('@/composables/useConfirm', async importOriginal => ({
  ...await importOriginal<typeof import('@/composables/useConfirm')>(),
  useConfirm: () => ({ confirm: async () => true }),
}))
vi.mock('@xterm/xterm', () => ({ Terminal: vi.fn() }))
vi.mock('@/router', () => ({ default: {} }))
vi.mock('@/composables/useTheme', () => ({ useTheme: () => ({ theme: { value: 'light' } }) }))
vi.mock('vue-router', () => ({ useRoute: () => ({ path: '/nodes' }), useRouter: () => ({ push: mocks.push }) }))

const defaultAdapter = request.defaults.adapter
enableAutoUnmount(afterEach)
afterEach(() => {
  request.defaults.adapter = defaultAdapter
  vi.restoreAllMocks()
  vi.clearAllMocks()
  vi.useRealTimers()
})

function signedIn() {
  const pinia = createPinia()
  const auth = useAuthStore(pinia)
  auth.$patch({ authenticated: true, username: 'admin', authChecked: true })
  return { pinia, auth }
}

function mockLogout(status: number | 'network') {
  const adapter: AxiosAdapter = async config => {
    if (status === 'network') throw new AxiosError('Network Error', 'ERR_NETWORK', config)
    const response = { config, status, statusText: '', data: {}, headers: {} }
    if (status !== 200) throw new AxiosError('Logout failed', undefined, config, undefined, response)
    return response
  }
  request.defaults.adapter = adapter
}

function renderLogout(pinia: ReturnType<typeof createPinia>) {
  const layout = mount(MainLayout, {
    shallow: true,
    global: { plugins: [pinia], renderStubDefaultSlot: true, stubs: { RouterView: true } },
  })
  return layout.findAll('dropdown-menu-item-stub').find(item => item.attributes('class')?.includes('text-destructive'))!
}

it.each(['network', 503] as const)('returns a failure and preserves authenticated state after logout %s', async (status) => {
  const { auth } = signedIn()
  mockLogout(status)
  expect(await auth.logout()).toEqual({ ok: false, error: expect.any(AxiosError) })
  expect(auth.isAuthenticated).toBe(true)
  expect(auth.username).toBe('admin')
})

it.each([200, 401])('clears the session and force-stops polling after logout HTTP %i', async (status) => {
  vi.useFakeTimers()
  const { pinia, auth } = signedIn()
  const nodes = useNodesStore(pinia)
  vi.spyOn(nodesApi, 'list').mockResolvedValue([])
  nodes.startPolling()
  mockLogout(status)
  const logout = renderLogout(pinia)
  expect(vi.getTimerCount()).toBe(1)
  await logout.trigger('click')
  await flushPromises()
  expect(auth.isAuthenticated).toBe(false)
  expect(auth.username).toBeNull()
  expect(vi.getTimerCount()).toBe(0)
  expect(mocks.success).toHaveBeenCalledOnce()
  expect(mocks.push).toHaveBeenCalledExactlyOnceWith('/login')
  expect(mocks.error).not.toHaveBeenCalled()
})

it('clears container create session state including sensitive lastForm on logout', async () => {
  const { pinia, auth } = signedIn()
  const createStore = useContainerCreateStore(pinia)
  createStore.minimize()
  createStore.lastForm = {
    image: 'nginx:latest',
    name: 'web',
    restart: 'no',
    network: 'bridge',
    ports: [],
    volumes: [],
    envs: [{ key: 'DB_PASSWORD', value: 'super-secret-logout-value' }],
  }
  createStore.streamLogs.push({ type: 'log', message: 'pulling image' })
  createStore.requestPrefill({
    image: 'redis:7',
    name: 'cache',
    restart: 'no',
    network: 'bridge',
    ports: [],
    volumes: [],
    envs: [{ key: 'API_TOKEN', value: 'prefill-secret-value' }],
  })
  expect(createStore.minimized).toBe(true)
  expect(createStore.hasTaskState).toBe(true)
  mockLogout(200)

  expect(await auth.logout()).toEqual({ ok: true })

  expect(createStore.minimized).toBe(false)
  expect(createStore.hasTaskState).toBe(false)
  expect(createStore.lastForm).toBeNull()
  expect(createStore.pendingPrefill).toBeNull()
  const serialized = JSON.stringify(createStore.$state)
  expect(serialized).not.toContain('super-secret-logout-value')
  expect(serialized).not.toContain('prefill-secret-value')
})

it('clears container create session state on 401 clearSession cleanup', () => {
  const { pinia, auth } = signedIn()
  const createStore = useContainerCreateStore(pinia)
  createStore.minimize()
  createStore.lastForm = {
    image: 'nginx:latest',
    name: 'web',
    restart: 'no',
    network: 'bridge',
    ports: [],
    volumes: [],
    envs: [{ key: 'DB_PASSWORD', value: 'clear-session-secret' }],
  }
  createStore.streamLogs.push({ type: 'log', message: 'pulling image' })

  auth.clearAuth()

  expect(createStore.minimized).toBe(false)
  expect(createStore.hasTaskState).toBe(false)
  expect(createStore.lastForm).toBeNull()
  expect(JSON.stringify(createStore.$state)).not.toContain('clear-session-secret')
})

it('shows an error and stays on the current page when the logout request fails', async () => {
  const { pinia, auth } = signedIn()
  vi.spyOn(nodesApi, 'list').mockResolvedValue([])
  mockLogout('network')
  const logout = renderLogout(pinia)
  await logout.trigger('click')
  await flushPromises()
  expect(mocks.error).toHaveBeenCalledOnce()
  expect(mocks.success).not.toHaveBeenCalled()
  expect(mocks.push).not.toHaveBeenCalled()
  expect(auth.isAuthenticated).toBe(true)
})

it('releases both polling subscribers when Nodes and MainLayout unmount', async () => {
  vi.useFakeTimers()
  const { pinia } = signedIn()
  const list = vi.spyOn(nodesApi, 'list').mockResolvedValue([])
  const options = { shallow: true, global: { plugins: [pinia], stubs: { RouterView: true } } }
  const layout = mount(MainLayout, options)
  const nodes = mount(Nodes, options)
  expect(vi.getTimerCount()).toBe(1)
  nodes.unmount()
  await vi.advanceTimersByTimeAsync(5000)
  expect(list).toHaveBeenCalledTimes(2)
  layout.unmount()
  expect(vi.getTimerCount()).toBe(0)
  await vi.advanceTimersByTimeAsync(10000)
  expect(list).toHaveBeenCalledTimes(2)
})
