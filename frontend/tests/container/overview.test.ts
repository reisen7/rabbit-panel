import { afterEach, expect, it, vi } from 'vitest'
import { createPinia } from 'pinia'
import { enableAutoUnmount, flushPromises, mount } from '@vue/test-utils'
import request from '@/utils/request'
import Containers from '@/features/container/Containers.vue'
import ContainerActions from '@/features/container/components/ContainerActions.vue'
import ContainerConfig from '@/features/container/components/ContainerConfig.vue'
import ContainerLogsDialog from '@/features/container/components/ContainerLogsDialog.vue'
import ContainerOverviewFilters from '@/features/container/components/ContainerOverviewFilters.vue'
import ContainerTerminal from '@/features/container/components/ContainerTerminal.vue'
import FileExplorer from '@/features/container/components/FileExplorer.vue'
import { containerApi } from '@/features/container/api'
import { useContainerStore } from '@/features/container/store'
import { setTargetNodeId } from '@/features/node/targetNode'
import type { ClusterContainer, ContainerNodeMetadata, ContainerOverview } from '@/features/container/types'

vi.mock('@xterm/xterm', () => ({ Terminal: vi.fn() }))
vi.mock('@/router', () => ({ default: {} }))
vi.mock('vue-router', () => ({ useRoute: () => ({ query: {} }), useRouter: () => ({}) }))

const node = (node_id: string, mode: ContainerNodeMetadata['mode']): ContainerNodeMetadata => ({
  mode, node_id, node_name: node_id, docker_healthy: true, docker_error: '', error: '', status: 'online', container_count: 1,
})
const row = (node_id: string, details: Partial<ClusterContainer> = {}): ClusterContainer => ({
  node_id, node_name: node_id, id: 'a1b2c3', name: 'web', image: 'nginx:stable', state: 'running',
  status: '', ports: '', memory: '', created: '', ...details,
})
const data: ContainerOverview = {
  containers: [row('master-id'), row('worker-1'), row('worker-2', { id: 'd3e4f5', name: 'db', image: 'postgres:17', state: 'exited' })],
  nodes: [node('master-id', 'master'), node('worker-1', 'worker'), node('worker-2', 'worker'), {
    ...node('broken', 'worker'), docker_healthy: false, docker_error: 'socket closed', container_count: 0,
  }],
}

enableAutoUnmount(afterEach)
afterEach(() => {
  vi.restoreAllMocks()
  vi.unstubAllGlobals()
  setTargetNodeId('')
})

it('keeps both aggregate URL forms on Master and preserves explicit row headers including empty Master', async () => {
  setTargetNodeId('selected-worker')
  const seen: unknown[] = []
  const adapter = vi.fn(async config => {
    seen.push([config.url, config.headers.get('X-Target-Node')])
    return { data: [], status: 200, statusText: 'OK', headers: {}, config }
  })
  await request.get('/containers/all?with_meta=1', { adapter })
  await request.get('/containers/all', { adapter, params: { with_meta: 1 }, headers: { 'x-target-node': 'worker-1' } })
  await request.get('/containers/stats', { adapter, headers: { 'x-target-node': '' } })
  await request.get('/containers/stats', { adapter, headers: { 'X-Target-Node': 'worker-1' } })
  await request.get('/containers/stats', { adapter })
  expect(seen).toEqual([
    ['/containers/all?with_meta=1', undefined], ['/containers/all', undefined],
    ['/containers/stats', ''], ['/containers/stats', 'worker-1'], ['/containers/stats', 'selected-worker'],
  ])
})

it('combines node, state, image and keyword filters, including container IDs', async () => {
  setTargetNodeId('selected-worker')
  const store = useContainerStore(createPinia())
  const list = vi.spyOn(containerApi, 'listOverview').mockResolvedValue(data)
  store.setOverview(true)
  await store.refreshDisplayedList()
  expect(list).toHaveBeenCalledOnce()
  expect(store.overviewWarnings.map(node => node.node_id)).toEqual(['broken'])
  store.nodeFilter = ''
  store.imageFilter = 'nginx:stable'
  store.setStatusFilter('running')
  store.setSearch('A1B2')
  expect(store.filteredContainers.map(row => row.nodeId)).toEqual([''])
  store.setSearch('NGINX')
  expect(store.filteredContainers.map(row => row.nodeId)).toEqual([''])
  store.nodeFilter = 'worker-2'
  expect(store.filteredContainers).toEqual([])
  store.imageFilter = 'postgres:17'
  store.setStatusFilter('exited')
  store.setSearch('DB')
  expect(store.filteredContainers.map(row => row.nodeId)).toEqual(['worker-2'])
})

it('pins stats, mutations and dialog targets to each visible row even when Docker IDs collide', async () => {
  setTargetNodeId('selected-worker')
  const pinia = createPinia()
  const store = useContainerStore(pinia)
  store.setOverview(true)
  store.setPageSize(2)
  store.sortField = 'id'
  const refresh = vi.spyOn(containerApi, 'listOverview').mockResolvedValue(data)
  const stats = vi.spyOn(containerApi, 'getStats').mockRejectedValue(new Error('no sample'))
  const mutate = vi.spyOn(containerApi, 'action').mockResolvedValue()
  const wrapper = mount(Containers, { shallow: true, global: { plugins: [pinia], renderStubDefaultSlot: true } })
  await flushPromises()
  expect(stats.mock.calls.map(([id, config]) => [id, config.headers])).toEqual([
    ['a1b2c3', { 'X-Target-Node': '' }], ['a1b2c3', { 'X-Target-Node': 'worker-1' }],
  ])
  const [master, worker] = wrapper.findAllComponents(ContainerActions)
  master!.vm.$emit('action', 'a1b2c3', 'start')
  worker!.vm.$emit('action', 'a1b2c3', 'stop')
  await flushPromises()
  expect(mutate.mock.calls).toEqual([['a1b2c3', 'start', ''], ['a1b2c3', 'stop', 'worker-1']])
  expect(refresh.mock.calls.length).toBeGreaterThan(1)
  for (const [event, component] of [
    ['logs', ContainerLogsDialog], ['config', ContainerConfig], ['terminal', ContainerTerminal], ['files', FileExplorer],
  ] as const) {
    worker!.vm.$emit(event, 'a1b2c3', 'web')
    await flushPromises()
    const dialog = wrapper.findComponent(component)
    expect(dialog.props()).toMatchObject({ nodeId: 'worker-1', nodeName: 'worker-1', visible: true })
  }
  master!.vm.$emit('logs', 'a1b2c3', 'web')
  await flushPromises()
  expect(wrapper.findComponent(ContainerLogsDialog).props('nodeId')).toBe('')
  expect(wrapper.findComponent(ContainerLogsDialog).props('nodeName')).toBe('master-id')
})

it('sends an explicit log stream header and never uses the selected Worker for a Master browser URL', async () => {
  setTargetNodeId('selected-worker')
  const fetch = vi.fn().mockImplementation(() => Promise.resolve(new Response('data: fixture\n\n')))
  vi.stubGlobal('fetch', fetch)
  const onLine = vi.fn()
  await containerApi.streamLogs('test', { nodeId: '', follow: true, signal: new AbortController().signal, onLine, onOpen: vi.fn() })
  expect(onLine).toHaveBeenCalledWith('fixture')
  expect(fetch).toHaveBeenCalledWith('/api/containers/logs?id=test&tail=100&follow=true',
    expect.objectContaining({ headers: { 'X-Target-Node': '', Accept: 'text/event-stream' } }))
  expect(containerApi.fileDownload('test', '/foo', '')).not.toContain('target_node')
  expect(new URL(containerApi.getTerminalWsUrl('test', 'worker-1')).searchParams.get('target_node')).toBe('worker-1')
})


it('supports explicit tail, timestamps, and Master empty node headers for log streams', async () => {
  setTargetNodeId('selected-worker')
  const fetch = vi.fn().mockImplementation(() => Promise.resolve(new Response('data: line\n\n')))
  vi.stubGlobal('fetch', fetch)
  const onLine = vi.fn()
  await containerApi.streamLogs('test', {
    nodeId: '', follow: false, tail: 250, timestamps: true,
    signal: new AbortController().signal, onLine, onOpen: vi.fn(),
  })
  expect(onLine).toHaveBeenCalledWith('line')
  expect(fetch).toHaveBeenLastCalledWith(
    '/api/containers/logs?id=test&tail=250&follow=false&timestamps=true',
    expect.objectContaining({ headers: { 'X-Target-Node': '', Accept: 'text/event-stream' } }),
  )

  await containerApi.streamLogs('test', {
    nodeId: 'worker-1', follow: false, timestamps: false,
    signal: new AbortController().signal, onLine, onOpen: vi.fn(),
  })
  expect(fetch).toHaveBeenLastCalledWith(
    '/api/containers/logs?id=test&tail=all&follow=false&timestamps=false',
    expect.objectContaining({ headers: { 'X-Target-Node': 'worker-1', Accept: 'text/event-stream' } }),
  )
})

it('strips Docker timestamps from old Worker responses only when timestamps are disabled', async () => {
  const fetch = vi.fn().mockImplementation(() => Promise.resolve(new Response(
    'data: 2026-12-23T10:15:30.123456789Z 2026-12-23 10:15:30 INFO app\n\n',
  )))
  vi.stubGlobal('fetch', fetch)

  const legacyLines: string[] = []
  await containerApi.streamLogs('test', {
    nodeId: 'worker-1', follow: true, timestamps: false,
    signal: new AbortController().signal, onOpen: vi.fn(), onLine: line => legacyLines.push(line),
  })
  expect(legacyLines).toEqual(['2026-12-23 10:15:30 INFO app'])

  fetch.mockImplementation(() => Promise.resolve(new Response(
    'data: 2026-12-23T10:15:30.123456789Z 2026-12-23 10:15:30 INFO app\n\n',
    { headers: { 'X-Log-Timestamps': '1' } },
  )))
  const newWorkerLines: string[] = []
  await containerApi.streamLogs('test', {
    nodeId: 'worker-1', follow: true, timestamps: false,
    signal: new AbortController().signal, onOpen: vi.fn(), onLine: line => newWorkerLines.push(line),
  })
  expect(newWorkerLines).toEqual(['2026-12-23T10:15:30.123456789Z 2026-12-23 10:15:30 INFO app'])

  fetch.mockImplementation(() => Promise.resolve(new Response(
    'data: 2026-12-23T10:15:30.123456789Z hello\n\n',
  )))
  const enabledLines: string[] = []
  await containerApi.streamLogs('test', {
    nodeId: 'worker-1', follow: true, timestamps: true,
    signal: new AbortController().signal, onOpen: vi.fn(), onLine: line => enabledLines.push(line),
  })
  expect(enabledLines).toEqual(['2026-12-23T10:15:30.123456789Z hello'])
})

it('forwards inspect options without breaking the default call', async () => {
  setTargetNodeId('worker-1')
  const get = vi.spyOn(request, 'get').mockResolvedValue({ data: { id: 'a1b2c3' } } as never)
  await containerApi.inspect('a1b2c3')
  expect(get).toHaveBeenLastCalledWith('/containers/inspect', {
    params: { id: 'a1b2c3' }, headers: { 'X-Target-Node': 'worker-1' },
  })
  const controller = new AbortController()
  await containerApi.inspect('a1b2c3', '', {
    signal: controller.signal, timeout: 1500, suppressErrorMessage: true,
  })
  expect(get).toHaveBeenLastCalledWith('/containers/inspect', {
    params: { id: 'a1b2c3' }, headers: { 'X-Target-Node': '' },
    signal: controller.signal, timeout: 1500, suppressErrorMessage: true,
  })
})

it('constrains long node names in the overview node filter', async () => {
  const longName = 'production-edge-node-with-a-very-long-identifier'
  const pinia = createPinia()
  const store = useContainerStore(pinia)
  store.setOverview(true)
  vi.spyOn(containerApi, 'listOverview').mockResolvedValue({
    containers: [],
    nodes: [node('master-id', 'master'), { ...node('worker-1', 'worker'), node_name: longName }],
  })
  await store.refreshDisplayedList()
  const wrapper = mount(ContainerOverviewFilters, { attachTo: document.body, global: { plugins: [pinia] } })
  const trigger = wrapper.find('[role="combobox"]')
  expect(trigger.classes()).toContain('min-w-0')
  expect(trigger.classes().join(' ')).toContain('truncate')
  await trigger.trigger('keydown', { key: 'ArrowDown' })
  const listbox = document.body.querySelector('[data-slot="select-content"][role="listbox"]')
  const options = [...(listbox?.querySelectorAll('[role="option"]') ?? [])]
  const longOption = options.find(option => option.textContent?.includes(longName))
  const label = [...(longOption?.querySelectorAll('span') ?? [])].find(span => span.getAttribute('title') === longName)
  expect(label?.className).toContain('truncate')
  expect(label?.getAttribute('title')).toBe(longName)
  listbox?.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape', bubbles: true }))
})
