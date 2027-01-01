import { afterEach, expect, it, vi } from 'vitest'
import { createPinia } from 'pinia'
import { AxiosError, type AxiosAdapter } from 'axios'
import { enableAutoUnmount, flushPromises, mount } from '@vue/test-utils'
import MainLayout from '@/layouts/MainLayout.vue'
import Nodes from '@/features/node/Nodes.vue'
import { useAgentStore } from '@/features/agent/store'
import { useAgentChat } from '@/features/agent/useAgentChat'
import { useDiagnosis } from '@/features/agent/useDiagnosis'
import { useComposeStore } from '@/features/compose/store'
import { composeApi } from '@/features/compose/api'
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
  vi.unstubAllGlobals()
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

function openSse() {
  let stream!: ReadableStreamDefaultController<Uint8Array>
  const cancel = vi.fn()
  const body = new ReadableStream<Uint8Array>({ start(controller) { stream = controller }, cancel })
  return {
    response: new Response(body),
    send: (frame: string) => stream.enqueue(new TextEncoder().encode(frame + '\n\n')),
    cancel,
  }
}

it('clearSession aborts diagnosis, clears agent state and discards pending history', async () => {
  const { pinia, auth } = signedIn()
  const agent = useAgentStore(pinia)
  const chat = useAgentChat(() => {})
  const diagnosis = useDiagnosis()
  const stream = openSse()
  let finishHistory!: (response: Response) => void
  const fetchMock = vi.fn()
    .mockImplementationOnce(() => new Promise<Response>(resolve => { finishHistory = resolve }))
    .mockResolvedValueOnce(Response.json({ enabled: true, api_url: 'url', api_key: 'key', model: 'model' }))
    .mockResolvedValueOnce(stream.response)
  vi.stubGlobal('fetch', fetchMock)
  agent.setMessages([{ role: 'user', content: 'private chat' }])
  agent.historyLoaded = true
  const version = agent.historyVersion
  const history = chat.loadHistory()
  const pending = diagnosis.diagnoseComposeFailure({ projectName: 'app', action: 'up', output: 'failed' })
  stream.send('data: {"type":"chunk","text":"private reply"}')
  await flushPromises()
  expect(agent.diagnosisReply).toBe('private reply')
  expect(agent.activity).toBe('diagnosing')

  auth.clearSession()
  expect(fetchMock.mock.calls[2]![1].signal.aborted).toBe(true)
  expect(stream.cancel).toHaveBeenCalledOnce()
  expect(agent.historyVersion).toBeGreaterThan(version)
  finishHistory(Response.json([{ role: 'user', content: 'old history' }]))
  await Promise.all([history, pending])
  expect(agent.messages).toEqual([])
  expect(agent.historyLoaded).toBe(false)
  expect(agent.diagnosisOpen).toBe(false)
  expect(agent.diagnosisStatus).toBe('idle')
  expect(agent.diagnosisTargetLabel).toBe('')
  expect(agent.diagnosisSummary).toBe('')
  expect(agent.diagnosisReply).toBe('')
  expect(agent.diagnosisError).toBe('')
  expect(agent.diagnosisNotices).toEqual([])
  expect(agent.isBusy).toBe(false)
})

it('clearSession aborts chat immediately and its finalizer cannot unlock a new chat', async () => {
  const { pinia, auth } = signedIn()
  const agent = useAgentStore(pinia)
  const chat = useAgentChat(() => {})
  const old = openSse()
  const fresh = openSse()
  const fetchMock = vi.fn().mockResolvedValueOnce(old.response).mockResolvedValueOnce(fresh.response)
  vi.stubGlobal('fetch', fetchMock)
  const pending = chat.sendMessage('old')
  old.send('data: {"type":"confirm","id":"old","command":"private"}')
  await flushPromises()
  expect(chat.confirmations.value).toHaveLength(1)

  old.send('data: {"type":"chunk","text":"late"}')
  auth.clearSession()
  expect(fetchMock.mock.calls[0]![1].signal.aborted).toBe(true)
  expect(old.cancel).toHaveBeenCalledOnce()
  expect(agent.isBusy).toBe(false)
  expect(chat.isThinking.value).toBe(false)
  expect(chat.confirmations.value).toEqual([])
  expect(agent.messages).toEqual([])

  const next = chat.sendMessage('new')
  await pending
  expect(agent.isChatBusy).toBe(true)
  expect(agent.messages).toEqual([{ role: 'user', content: 'new' }])
  fresh.send('data: [DONE]')
  await next
  expect(agent.isBusy).toBe(false)
})

it('clearSession wipes Compose files and stops queued SSE output and detached recovery polls', async () => {
  vi.useFakeTimers()
  const { pinia, auth } = signedIn()
  const compose = useComposeStore(pinia)
  const stream = openSse()
  const fetchMock = vi.fn()
    .mockResolvedValueOnce(new Response(null, { status: 524 }))
    .mockResolvedValueOnce(stream.response)
  vi.stubGlobal('fetch', fetchMock)
  const poll = vi.spyOn(composeApi, 'actionStatus').mockRejectedValue(new Error('offline'))
  const status = vi.spyOn(composeApi, 'status').mockResolvedValue({ name: 'app', status: 'running' })
  compose.selectedProject = 'other'
  const recovering = compose.executeAction('other', 'pull')
  await vi.advanceTimersByTimeAsync(0)
  expect(vi.getTimerCount()).toBe(1)
  compose.projects = [{ name: 'app', status: 'stopped' }]
  compose.selectedProject = 'app'
  compose.fileContent = 'services: {}'
  compose.envContent = 'PASSWORD=private'
  compose.envExists = true
  const pending = compose.executeAction('app', 'up')
  stream.send('event: log\ndata: starting')
  await vi.advanceTimersByTimeAsync(0)
  expect(compose.actionOutput).toContain('starting')

  stream.send('event: log\ndata: late\n\nevent: done\ndata: success')
  auth.clearSession()
  expect(fetchMock.mock.calls.every(([, init]) => init.signal.aborted)).toBe(true)
  expect(stream.cancel).toHaveBeenCalledOnce()
  expect(vi.getTimerCount()).toBe(0)
  expect(compose.projects).toEqual([])
  expect(compose.selectedProject).toBeNull()
  expect(compose.fileContent).toBe('')
  expect(compose.envContent).toBe('')
  expect(compose.envExists).toBe(false)
  expect(compose.actionLoading).toBe(false)
  await Promise.all([pending, recovering])
  expect(compose.actionOutput).toBe('')
  expect(compose.actionResult).toBeNull()
  expect(status).not.toHaveBeenCalled()
  expect(poll).toHaveBeenCalledOnce()
})

it('late Compose reads and writes cannot restore secrets or remove a new session write lock', async () => {
  const { pinia, auth } = signedIn()
  const compose = useComposeStore(pinia)
  let finishRead!: (value: { content: string; revision: string }) => void
  let finishOld!: (value: string) => void
  let finishNew!: (value: string) => void
  vi.spyOn(composeApi, 'getFile').mockImplementation(() => new Promise(resolve => { finishRead = resolve }))
  const save = vi.spyOn(composeApi, 'saveEnvFile')
    .mockImplementationOnce(() => new Promise(resolve => { finishOld = resolve }))
    .mockImplementationOnce(() => new Promise(resolve => { finishNew = resolve }))
  compose.selectedProject = 'app'
  const read = compose.loadFileContent('app')
  const old = compose.saveEnvContent('app', 'PASSWORD=private')
  auth.clearSession()

  compose.selectedProject = 'app'
  const fresh = compose.saveEnvContent('app', 'PORT=8080')
  expect(save).toHaveBeenCalledTimes(2)
  finishRead({ content: 'old YAML', revision: 'old' })
  finishOld('old')
  await read
  expect(await old).toBe(false)
  expect(compose.fileContent).toBe('')
  expect(compose.envContent).toBe('')
  expect(compose.envSaving).toBe(true)
  expect(await compose.saveEnvContent('app', 'PORT=9000')).toBe(false)
  finishNew('new')
  expect(await fresh).toBe(true)
  expect(compose.envContent).toBe('PORT=8080')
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
