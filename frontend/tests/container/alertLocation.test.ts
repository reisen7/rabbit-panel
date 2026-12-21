import { afterEach, expect, it, vi } from 'vitest'
import { createPinia } from 'pinia'
import { createMemoryHistory, createRouter, RouterLink } from 'vue-router'
import { enableAutoUnmount, flushPromises, mount } from '@vue/test-utils'
import { useI18n } from '@/composables/useI18n'
import Containers from '@/features/container/Containers.vue'
import ContainerLogsDialog from '@/features/container/components/ContainerLogsDialog.vue'
import { containerApi } from '@/features/container/api'
import { containerLocation, findLocatedContainer, resolveContainerNode } from '@/features/container/location'
import { useContainerStore } from '@/features/container/store'
import AlertHistory from '@/features/notify/components/AlertHistory.vue'
import * as notifyApi from '@/features/notify/api'
import { nodesApi } from '@/features/node/api'
import { getTargetNodeId, setTargetNodeId } from '@/features/node/targetNode'
import type { NodeInfo } from '@/features/node/types'
import type { ContainerInfo } from '@/features/container/types'

const toast = vi.hoisted(() => ({ warning: vi.fn() }))
vi.mock('@/composables/useToast', () => ({ useToast: () => toast, toast }))
vi.mock('@xterm/xterm', () => ({ Terminal: vi.fn() }))
vi.mock('@/router', () => ({ default: {} }))

const row = (id: string, name: string): ContainerInfo => ({
  id, name, image: 'nginx', state: 'exited', status: '', ports: '', memory: '', created: '',
})
const nodes = ['master-id', 'worker-1', 'worker-2'].map((id, index): NodeInfo => ({
  id, name: id, address: '', mode: index ? 'worker' : 'master', status: 'online',
  cpu: 0, memory: 0, disk: 0, containers: 0, last_seen: '', labels: {},
}))
const createTestRouter = () => createRouter({
  history: createMemoryHistory(),
  routes: [
    { name: 'history', path: '/history', component: { template: '<div />' } },
    { name: 'containers', path: '/containers', component: Containers },
  ],
})

enableAutoUnmount(afterEach)
afterEach(() => {
  vi.restoreAllMocks()
  vi.clearAllMocks()
  setTargetNodeId('')
  localStorage.clear()
})

it('prefers exact ID, accepts short / full IDs and only falls back to an unambiguous name', () => {
  const exact = row('a1b2c3024680', 'demo')
  const other = row('a1b2c3135792', 'demo')
  const named = row('98760f842abc', 'fixture')
  const rows = [exact, other, named]
  expect(findLocatedContainer(rows, exact.id, 'fixture', false)).toBe(exact)
  expect(findLocatedContainer(rows, exact.id + 'a'.repeat(52), '', false)).toBe(exact)
  expect(findLocatedContainer(rows, 'a1b2c30', 'fixture', false)).toBe(exact)
  expect(findLocatedContainer(rows, 'a1b2c3', '', false)).toBeUndefined()
  expect(findLocatedContainer(rows, 'gone', 'demo', false)).toBeUndefined()
  expect(findLocatedContainer(rows, 'gone', '/fixture', false)).toBe(named)
})

it('creates alert links that select the correct node, reveal the target page and open logs only once', async () => {
  setTargetNodeId('worker-2')
  const pinia = createPinia()
  const store = useContainerStore(pinia)
  store.setPageSize(1)
  store.setSearch('unrelated filter')
  const router = createTestRouter()
  await router.push('/history')
  vi.spyOn(nodesApi, 'list').mockResolvedValue(nodes)
  const list = vi.spyOn(containerApi, 'list').mockImplementation(async (_, nodeId) => nodeId === 'worker-1'
    ? [row('other', 'aaa'), row('target', 'web')] : [row('wrong', 'web')])
  vi.spyOn(notifyApi, 'getNotifyHistory').mockResolvedValue({ data: [{
    node_id: 'worker-1', node_name: 'worker-1', container_id: 'targ', container_name: 'web',
    event_type: 'unhealthy', title: 'test', status: 'sent', id: 1, created_at: '', content: '',
  }] } as Awaited<ReturnType<typeof notifyApi.getNotifyHistory>>)
  const history = mount(AlertHistory, { global: { plugins: [router], stubs: { Card: { template: '<div><slot /></div>' } } } })
  await flushPromises()
  const links = history.findAllComponents(RouterLink)
  expect(links.map(link => router.resolve(link.props('to')).query)).toEqual([
    { node: 'worker-1', container: 'targ', name: 'web', action: 'locate' },
    { node: 'worker-1', container: 'targ', name: 'web', action: 'logs' },
  ])
  await links[1]!.get('a').trigger('click')
  await flushPromises()
  const page = mount(Containers, { shallow: true, global: { plugins: [pinia, router], renderStubDefaultSlot: true } })
  await flushPromises()
  expect(list).toHaveBeenLastCalledWith(true, 'worker-1')
  expect(getTargetNodeId()).toBe('worker-1')
  expect(store.currentPage).toBe(2)
  expect(page.find('[id^="container-row-"]').classes()).toContain('bg-primary/10')
  const dialog = page.findComponent(ContainerLogsDialog)
  expect(dialog.props()).toMatchObject({ nodeId: 'worker-1', containerId: 'target', visible: true })
  expect(router.currentRoute.value.query).toEqual({})
  dialog.vm.$emit('update:visible', false)
  await router.replace({ query: { next: 'unrelated' } })
  await flushPromises()
  expect(dialog.props('visible')).toBe(false)
  expect(list).toHaveBeenCalledOnce()
})

it.each(['master-id', '', 'master', 'MASTER'])('maps Master alias %j to an empty target and reports a deleted container', async nodeId => {
  setTargetNodeId('worker-1')
  const router = createTestRouter()
  await router.push(containerLocation(nodeId, 'deleted', 'web', 'logs'))
  vi.spyOn(nodesApi, 'list').mockResolvedValue(nodes)
  const list = vi.spyOn(containerApi, 'list').mockResolvedValue([])
  const page = mount(Containers, { shallow: true, global: { plugins: [createPinia(), router] } })
  await flushPromises()
  expect(list).toHaveBeenLastCalledWith(true, '')
  expect(getTargetNodeId()).toBe('')
  expect(toast.warning).toHaveBeenCalledWith(useI18n().t('container.locateContainerMissing', { name: 'web' }))
  expect(page.findComponent(ContainerLogsDialog).props('visible')).toBe(false)
  expect(router.currentRoute.value.query).toEqual({})
})

it('resolves literal master aliases to Master even when the master record is missing', () => {
  expect(resolveContainerNode(nodes, 'master')).toEqual({ nodeId: '', selectedId: 'master-id', available: true })
  expect(resolveContainerNode(nodes, 'MASTER')).toEqual({ nodeId: '', selectedId: 'master-id', available: true })
  expect(resolveContainerNode([], 'master')).toEqual({ nodeId: '', selectedId: '', available: true })
  expect(resolveContainerNode([], 'MASTER')).toEqual({ nodeId: '', selectedId: '', available: true })
  expect(resolveContainerNode(nodes, 'removed-worker')).toBeNull()
})

it('reports fetch outcomes for applied, superseded and failed requests', async () => {
  setTargetNodeId('worker-1')
  const store = useContainerStore(createPinia())
  let finish!: (rows: ContainerInfo[]) => void
  vi.spyOn(containerApi, 'list')
    .mockImplementationOnce(() => new Promise(resolve => { finish = resolve }))
    .mockRejectedValueOnce(new Error('worker offline'))
    .mockResolvedValueOnce([row('current', 'web')])
  const old = store.fetchContainers()
  store.prepareNodeSwitch()
  expect(await store.fetchContainers()).toBe('failed')
  expect(store.error).toBe('worker offline')
  expect(await store.fetchContainers()).toBe('applied')
  finish([row('stale', 'web')])
  expect(await old).toBe('superseded')
  expect(store.containers.map(item => item.id)).toEqual(['current'])
})

it('does not report a missing container or open logs when a locate fetch is superseded by node switches', async () => {
  setTargetNodeId('worker-2')
  const pinia = createPinia()
  const store = useContainerStore(pinia)
  const router = createTestRouter()
  await router.push(containerLocation('worker-1', 'target', 'web', 'logs'))
  vi.spyOn(nodesApi, 'list').mockResolvedValue(nodes)
  const pending: Array<{ nodeId: string; resolve: (rows: ContainerInfo[]) => void }> = []
  vi.spyOn(containerApi, 'list').mockImplementation((_refresh, nodeId) => new Promise(resolve => {
    pending.push({ nodeId: nodeId ?? '', resolve })
  }))
  const page = mount(Containers, { shallow: true, global: { plugins: [pinia, router], renderStubDefaultSlot: true } })
  await flushPromises()
  expect(pending.map(call => call.nodeId)).toEqual(['worker-1'])

  store.prepareNodeSwitch()
  setTargetNodeId('')
  const masterFetch = store.fetchContainers()
  expect(pending.map(call => call.nodeId)).toEqual(['worker-1', ''])
  pending[1]!.resolve([])
  expect(await masterFetch).toBe('applied')

  store.prepareNodeSwitch()
  setTargetNodeId('worker-1')
  const workerFetch = store.fetchContainers()
  expect(pending.map(call => call.nodeId)).toEqual(['worker-1', '', 'worker-1'])

  pending[0]!.resolve([row('wrong', 'web')])
  await flushPromises()
  expect(toast.warning).not.toHaveBeenCalled()
  expect(page.findComponent(ContainerLogsDialog).props('visible')).toBe(false)
  expect(router.currentRoute.value.query).toMatchObject({ node: 'worker-1', container: 'target', action: 'logs' })

  pending[2]!.resolve([row('target', 'web')])
  expect(await workerFetch).toBe('applied')
  await flushPromises()
  expect(store.containers.map(item => item.id)).toEqual(['target'])
  expect(toast.warning).not.toHaveBeenCalled()
  expect(page.findComponent(ContainerLogsDialog).props('visible')).toBe(false)
})

it('reports an unknown node without opening logs from the currently selected node', async () => {
  setTargetNodeId('worker-2')
  const router = createTestRouter()
  await router.push(containerLocation('removed-worker', '', 'web', 'logs'))
  vi.spyOn(nodesApi, 'list').mockResolvedValue(nodes)
  const list = vi.spyOn(containerApi, 'list').mockResolvedValue([row('wrong', 'web')])
  const page = mount(Containers, { shallow: true, global: { plugins: [createPinia(), router] } })
  await flushPromises()
  expect(toast.warning).toHaveBeenCalledWith(useI18n().t('container.locateNodeMissing', { node: 'removed-worker' }))
  expect(page.findComponent(ContainerLogsDialog).props('visible')).toBe(false)
  expect(list).toHaveBeenCalledWith(undefined, 'worker-2')
  expect(router.currentRoute.value.query).toEqual({})
})
