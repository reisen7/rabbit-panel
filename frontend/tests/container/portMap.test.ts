import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { defineComponent, h, nextTick, reactive } from 'vue'
import { createPinia, setActivePinia } from 'pinia'
import { DOMWrapper, enableAutoUnmount, flushPromises, mount } from '@vue/test-utils'
import PortMapDialog from '@/features/container/components/PortMapDialog.vue'
import { containerApi } from '@/features/container/api'
import {
  filterPortMappings,
  findNextFreePort,
  findPortConflictKeys,
  portConflictKey,
  summarizePortMap,
} from '@/features/container/portMap'
import { useNodesStore } from '@/features/node/store'
import { setTargetNodeId } from '@/features/node/targetNode'
import request from '@/utils/request'
import i18n from '@/locales'
import type { ContainerNodeMetadata, PortMapping } from '@/features/container/types'
import type { NodeInfo } from '@/features/node/types'

const toastMock = vi.hoisted(() => ({
  success: vi.fn(),
  error: vi.fn(),
  warning: vi.fn(),
  info: vi.fn(),
  loading: vi.fn(),
  dismiss: vi.fn(),
}))
const copyTextMock = vi.hoisted(() => vi.fn())

vi.mock('@/composables/useToast', () => ({
  useToast: () => toastMock,
  toast: toastMock,
}))
vi.mock('@/utils/clipboard', () => ({ copyText: copyTextMock }))

enableAutoUnmount(afterEach)

function mapping(overrides: Partial<PortMapping> = {}): PortMapping {
  return {
    node_id: 'worker-a',
    node_name: 'Worker A',
    container_id: 'container-a',
    container_name: 'web',
    container_state: 'running',
    image: 'nginx:latest',
    host_ip: '0.0.0.0',
    host_port: 8080,
    container_port: 80,
    protocol: 'tcp',
    public: true,
    ...overrides,
  }
}

function nodeMeta(overrides: Partial<ContainerNodeMetadata> = {}): ContainerNodeMetadata {
  return {
    node_id: 'worker-a',
    node_name: 'Worker A',
    mode: 'worker',
    status: 'online',
    docker_healthy: true,
    docker_error: '',
    error: '',
    container_count: 1,
    ...overrides,
  }
}

function nodeInfo(id: string, name: string, mode: 'master' | 'worker' = 'worker'): NodeInfo {
  return {
    id,
    name,
    address: '10.0.0.1:3958',
    mode,
    status: 'online',
    cpu: 0,
    memory: 0,
    disk: 0,
    containers: 0,
    last_seen: '',
    labels: {},
  }
}

function q<T extends Element = HTMLElement>(selector: string): DOMWrapper<T> {
  const element = document.body.querySelector<T>(selector)
  if (!element) throw new Error(`element not found: ${selector}`)
  return new DOMWrapper<T>(element)
}

function exists(selector: string): boolean {
  return document.body.querySelector(selector) !== null
}

const t = (key: string, params?: Record<string, unknown>) =>
  params ? i18n.global.t(key, params) : i18n.global.t(key)

beforeEach(() => {
  i18n.global.locale.value = 'zh-CN'
  setTargetNodeId('')
  for (const fn of Object.values(toastMock)) fn.mockReset()
  copyTextMock.mockReset()
  copyTextMock.mockResolvedValue(true)
})

afterEach(() => {
  vi.restoreAllMocks()
  setTargetNodeId('')
})

describe('port map pure helpers', () => {
  const items = [
    mapping({ node_id: 'worker-a', node_name: 'Worker A', container_id: 'c1', container_name: 'web', host_port: 8080 }),
    mapping({
      node_id: 'worker-a', node_name: 'Worker A', container_id: 'c2', container_name: 'api',
      host_ip: '', host_port: 8080, container_port: 9000, protocol: 'tcp', public: false,
      container_state: 'exited',
    }),
    mapping({
      node_id: 'worker-b', node_name: 'Worker B', container_id: 'c3', container_name: 'db',
      image: 'postgres:16', host_port: 5432, container_port: 5432, protocol: 'udp',
      container_state: 'running', public: false,
    }),
  ]

  it('filters by search, exposure, running state and node', () => {
    expect(filterPortMappings(items, { query: 'WEB' }).map(item => item.container_id)).toEqual(['c1'])
    expect(filterPortMappings(items, { query: '9000' }).map(item => item.container_id)).toEqual(['c2'])
    expect(filterPortMappings(items, { query: 'worker b' }).map(item => item.container_id)).toEqual(['c3'])
    expect(filterPortMappings(items, { query: '8080' }).map(item => item.container_id)).toEqual(['c1', 'c2'])
    expect(filterPortMappings(items, { query: 'udp' }).map(item => item.container_id)).toEqual(['c3'])
    expect(filterPortMappings(items, { exposure: 'public' }).map(item => item.container_id)).toEqual(['c1'])
    expect(filterPortMappings(items, { exposure: 'local' }).map(item => item.container_id)).toEqual(['c2', 'c3'])
    expect(filterPortMappings(items, { runningOnly: true }).map(item => item.container_id)).toEqual(['c1', 'c3'])
    expect(filterPortMappings(items, { nodeId: 'worker-b' }).map(item => item.container_id)).toEqual(['c3'])
    expect(filterPortMappings(items, { nodeId: '' })).toHaveLength(3)
  })

  it('marks conflicts only for distinct containers sharing node, port and protocol', () => {
    expect(portConflictKey(items[0]!)).toBe('worker-a|8080|tcp')
    expect(portConflictKey(mapping({ protocol: 'UDP' }))).toBe('worker-a|8080|udp')
    const conflictKeys = findPortConflictKeys([
      ...items,
      mapping({ container_id: 'c1', container_port: 81 }),
      mapping({ node_id: 'worker-b', container_id: 'c4', host_port: 8080 }),
      mapping({ node_id: 'worker-a', container_id: 'c5', host_port: 8080, protocol: 'udp' }),
    ])
    expect([...conflictKeys]).toEqual(['worker-a|8080|tcp'])
  })

  it('finds the next free port with protocol/node filters and validates boundaries', () => {
    const busy = [
      mapping({ node_id: 'worker-a', host_port: 8080, protocol: 'tcp' }),
      mapping({ node_id: 'worker-a', host_port: 8081, protocol: 'udp' }),
      mapping({ node_id: 'worker-b', host_port: 8082, protocol: 'tcp' }),
    ]
    expect(findNextFreePort(busy, 8080)).toBe(8083)
    expect(findNextFreePort(busy, 8080, { nodeId: 'worker-a', protocol: 'tcp' })).toBe(8081)
    expect(findNextFreePort(busy, 8080, { nodeId: 'worker-a', protocol: 'udp' })).toBe(8080)
    expect(findNextFreePort(busy, 8081, { nodeId: 'worker-a' })).toBe(8082)
    expect(findNextFreePort(busy, 8080, { nodeId: 'worker-b', protocol: 'tcp' })).toBe(8080)
    expect(findNextFreePort(busy, 8080, { protocol: 'all' })).toBe(8083)

    expect(findNextFreePort([mapping({ host_port: 65535 })], 65535)).toBeNull()
    expect(findNextFreePort([], 65535)).toBe(65535)
    expect(findNextFreePort([], 65536)).toBeNull()
    expect(findNextFreePort([], 0)).toBeNull()
    expect(findNextFreePort([], -1)).toBeNull()
    expect(findNextFreePort([], Number.NaN)).toBeNull()
    expect(findNextFreePort([], 80.5)).toBeNull()
  })

  it('summarizes total, unique, public and conflicting mappings', () => {
    expect(summarizePortMap(items)).toEqual({
      total: 3,
      uniquePorts: 2,
      publicCount: 1,
      conflictCount: 1,
    })
    expect(summarizePortMap([])).toEqual({
      total: 0,
      uniquePorts: 0,
      publicCount: 0,
      conflictCount: 0,
    })
  })
})

describe('containerApi port map endpoints', () => {
  it('requests current-node ports with target header and normalizes missing arrays', async () => {
    const controller = new AbortController()
    const getSpy = vi.spyOn(request, 'get').mockResolvedValueOnce({ data: {} } as never)

    const result = await containerApi.ports('worker-a', controller.signal)

    expect(getSpy).toHaveBeenCalledWith('/containers/ports', {
      headers: { 'X-Target-Node': 'worker-a' },
      signal: controller.signal,
      suppressErrorMessage: true,
    })
    expect(result.ports).toEqual([])
  })

  it('requests all-node ports and normalizes ports and nodes', async () => {
    const controller = new AbortController()
    const nodes = [nodeMeta()]
    const getSpy = vi.spyOn(request, 'get').mockResolvedValueOnce({
      data: { ports: [mapping()], nodes },
    } as never)

    const result = await containerApi.allPorts(controller.signal)

    expect(getSpy).toHaveBeenCalledWith('/containers/all/ports', {
      signal: controller.signal,
      suppressErrorMessage: true,
    })
    expect(result.ports).toHaveLength(1)
    expect(result.nodes).toEqual(nodes)

    getSpy.mockResolvedValueOnce({ data: undefined } as never)
    expect(await containerApi.allPorts()).toEqual({ ports: [], nodes: [] })
  })
})

function mountDialog(options: {
  visible?: boolean
  initialScope?: 'current' | 'all'
  nodes?: NodeInfo[]
} = {}) {
  const pinia = createPinia()
  setActivePinia(pinia)
  const nodesStore = useNodesStore()
  nodesStore.nodes = options.nodes ?? [nodeInfo('master-id', 'master', 'master'), nodeInfo('worker-a', 'Worker A')]
  const state = reactive({ visible: options.visible ?? true })
  const locate = vi.fn()
  const Root = defineComponent({
    setup() {
      return () => h(PortMapDialog, {
        visible: state.visible,
        initialScope: options.initialScope ?? 'current',
        'onUpdate:visible': (value: boolean) => { state.visible = value },
        onLocate: locate,
      })
    },
  })
  const wrapper = mount(Root, {
    attachTo: document.body,
    global: { plugins: [pinia] },
  })
  return { wrapper, state, locate, nodesStore }
}

describe('PortMapDialog', () => {
  it('renders mappings, highlights public bindings and conflicts, and summarizes them', async () => {
    setTargetNodeId('worker-a')
    vi.spyOn(containerApi, 'ports').mockResolvedValue({
      ports: [
        mapping({ container_id: 'c1', container_name: 'web', host_port: 8080, public: true }),
        mapping({
          container_id: 'c2', container_name: 'api', host_port: 8080, container_port: 9000,
          host_ip: '', public: false, container_state: 'exited',
        }),
      ],
    })
    mountDialog()
    await flushPromises()

    expect(containerApi.ports).toHaveBeenCalledWith('worker-a', expect.any(AbortSignal))
    expect(q('[data-testid="portmap-table"]').findAll('[data-testid="port-row"]')).toHaveLength(2)
    expect(document.body.querySelectorAll('[data-testid="port-public-badge"]')).toHaveLength(1)
    expect(document.body.querySelectorAll('[data-testid="port-conflict-badge"]')).toHaveLength(2)
    expect(q('[data-testid="summary-total"]').text()).toContain('2')
    expect(q('[data-testid="summary-public"]').text()).toContain('1')
    expect(q('[data-testid="summary-conflict"]').text()).toContain('1')
    expect(q('[data-testid="portmap-table"]').text()).toContain('0.0.0.0')
    expect(q('[data-testid="portmap-table"]').text()).toContain(t('container.stopped'))
  })

  it('computes the next free port, validates input and copies it', async () => {
    setTargetNodeId('worker-a')
    vi.spyOn(containerApi, 'ports').mockResolvedValue({
      ports: [
        mapping({ host_port: 8080, protocol: 'tcp' }),
        mapping({ host_port: 8081, protocol: 'udp' }),
      ],
    })
    mountDialog()
    await flushPromises()

    expect(q('[data-testid="next-free-port"]').text()).toContain('8082')
    await q<HTMLInputElement>('[data-testid="copy-free-port"]').trigger('click')
    await flushPromises()
    expect(copyTextMock).toHaveBeenCalledWith('8082')
    expect(toastMock.success).toHaveBeenCalledWith(t('container.portMap.copied', { port: 8082 }))

    const input = q<HTMLInputElement>('[data-testid="find-port-input"]')
    await input.setValue('9000')
    await nextTick()
    expect(q('[data-testid="next-free-port"]').text()).toContain('9000')

    await input.setValue('70000')
    await nextTick()
    expect(q('[data-testid="next-free-port"]').text()).toContain(t('container.portMap.invalidStartPort'))
    expect(q<HTMLButtonElement>('[data-testid="copy-free-port"]').element.disabled).toBe(true)

    await input.setValue('65535')
    await nextTick()
    expect(q('[data-testid="next-free-port"]').text()).toContain('65535')
  })

  it('switches scope, aborts stale requests and renders degraded node warnings', async () => {
    setTargetNodeId('worker-a')
    let resolveCurrent!: (value: { ports: PortMapping[] }) => void
    let currentSignal!: AbortSignal
    vi.spyOn(containerApi, 'ports').mockImplementationOnce((_nodeId, signal) => {
      currentSignal = signal!
      return new Promise(resolve => { resolveCurrent = resolve })
    })
    const allPorts = vi.spyOn(containerApi, 'allPorts').mockResolvedValue({
      ports: [mapping({ node_id: 'worker-b', node_name: 'Worker B', container_id: 'c9', container_name: 'db' })],
      nodes: [
        nodeMeta({ node_id: 'master-id', node_name: 'master', mode: 'master' }),
        nodeMeta({
          node_id: 'worker-b', node_name: 'Worker B', status: 'offline',
          docker_healthy: false, docker_error: 'socket unavailable', error: 'worker offline',
        }),
        nodeMeta({
          node_id: 'worker-c', node_name: 'Worker C', status: 'online',
          docker_healthy: true, error: 'query boom',
        }),
      ],
    })

    const { state } = mountDialog()
    await flushPromises()
    expect(q('[data-testid="scope-current"]').attributes('aria-pressed')).toBe('true')

    await q('[data-testid="scope-all"]').trigger('click')
    await flushPromises()

    expect(currentSignal.aborted).toBe(true)
    expect(allPorts).toHaveBeenCalledWith(expect.any(AbortSignal))
    expect(q('[data-testid="scope-all"]').attributes('aria-pressed')).toBe('true')
    expect(q('[data-testid="portmap-table"]').text()).toContain('db')
    expect(q('[data-testid="portmap-table"]').text()).toContain('Worker B')
    expect(q('[data-testid="node-degradation-alert"]').text()).toContain('Worker B')
    expect(q('[data-testid="node-degradation-alert"]').text()).toContain(t('container.portMap.offline'))
    expect(q('[data-testid="node-degradation-alert"]').text()).toContain(t('container.portMap.dockerUnavailable'))
    expect(q('[data-testid="node-degradation-alert"]').text()).toContain('query boom')
    expect(q('[data-testid="partial-port-warning"]').text()).toBe(t('container.portMap.partialWarning'))

    resolveCurrent({ ports: [mapping({ container_name: 'stale-container' })] })
    await flushPromises()
    expect(q('[data-testid="portmap-table"]').text()).not.toContain('stale-container')

    state.visible = false
    await flushPromises()
    expect(exists('[data-testid="portmap-table"]')).toBe(false)
  })

  it('refetches on node change while open in current scope and aborts on close', async () => {
    setTargetNodeId('worker-a')
    let firstSignal!: AbortSignal
    let resolveFirst!: (value: { ports: PortMapping[] }) => void
    const ports = vi.spyOn(containerApi, 'ports')
      .mockImplementationOnce((_nodeId, signal) => {
        firstSignal = signal!
        return new Promise(resolve => { resolveFirst = resolve })
      })
      .mockResolvedValueOnce({ ports: [mapping({ container_name: 'on-b' })] })
    const { state } = mountDialog()
    await flushPromises()
    expect(q('[data-testid="portmap-table"]').text()).toContain(t('container.portMap.loading'))

    setTargetNodeId('worker-b')
    await nextTick()
    await flushPromises()

    expect(ports).toHaveBeenCalledTimes(2)
    expect(ports).toHaveBeenLastCalledWith('worker-b', expect.any(AbortSignal))
    expect(firstSignal.aborted).toBe(true)
    resolveFirst({ ports: [mapping({ container_name: 'stale-a' })] })
    await flushPromises()
    expect(q('[data-testid="portmap-table"]').text()).toContain('on-b')
    expect(q('[data-testid="portmap-table"]').text()).not.toContain('stale-a')

    // Keep one request in flight and verify closing the dialog aborts it.
    let pendingSignal!: AbortSignal
    ports.mockImplementationOnce((_nodeId, signal) => {
      pendingSignal = signal!
      return new Promise(() => {})
    })
    await q('[data-testid="refresh-ports"]').trigger('click')
    expect(pendingSignal.aborted).toBe(false)
    state.visible = false
    await nextTick()
    expect(pendingSignal.aborted).toBe(true)
  })

  it('emits locate and closes when a container name is clicked', async () => {
    setTargetNodeId('worker-a')
    vi.spyOn(containerApi, 'ports').mockResolvedValue({
      ports: [mapping({ node_id: 'worker-a', container_id: 'c1', container_name: 'web' })],
    })
    const { state, locate } = mountDialog()
    await flushPromises()

    await q('[data-testid="locate-container"]').trigger('click')
    await nextTick()

    expect(locate).toHaveBeenCalledWith({
      nodeId: 'worker-a',
      containerId: 'c1',
      containerName: 'web',
      allNodes: false,
    })
    expect(state.visible).toBe(false)
  })

  it('stamps current-scope rows with the authoritative target node identity', async () => {
    setTargetNodeId('worker-a')
    vi.spyOn(containerApi, 'ports').mockResolvedValue({
      ports: [mapping({
        node_id: 'master',
        node_name: 'master',
        container_id: 'c1',
        container_name: 'web',
      })],
    })
    const { locate } = mountDialog()
    await flushPromises()

    await q('[data-testid="locate-container"]').trigger('click')
    await nextTick()

    expect(locate).toHaveBeenCalledWith({
      nodeId: 'worker-a',
      containerId: 'c1',
      containerName: 'web',
      allNodes: false,
    })
  })

  it('clears stale rows immediately on scope switch and keeps free port disabled on failure', async () => {
    setTargetNodeId('worker-a')
    let rejectCurrent!: (error: Error) => void
    vi.spyOn(containerApi, 'allPorts').mockResolvedValue({
      ports: [mapping({ node_id: 'worker-b', node_name: 'Worker B', container_id: 'c9', container_name: 'db' })],
      nodes: [nodeMeta({ node_id: 'worker-b', node_name: 'Worker B' })],
    })
    vi.spyOn(containerApi, 'ports').mockImplementationOnce(() =>
      new Promise((_resolve, reject) => { rejectCurrent = reject }),
    )
    mountDialog({ initialScope: 'all' })
    await flushPromises()
    expect(q('[data-testid="portmap-table"]').text()).toContain('db')
    expect(q('[data-testid="next-free-port"]').text()).toContain('8081')

    await q('[data-testid="scope-current"]').trigger('click')
    expect(q('[data-testid="portmap-table"]').findAll('[data-testid="port-row"]')).toHaveLength(0)
    expect(q('[data-testid="portmap-table"]').text()).not.toContain('db')
    expect(document.body.querySelector('[data-testid="next-free-port"]')).toBeNull()
    expect(q<HTMLButtonElement>('[data-testid="copy-free-port"]').element.disabled).toBe(true)

    rejectCurrent(new Error('boom'))
    await flushPromises()
    expect(q('[data-testid="portmap-table"]').text()).toContain(t('container.portMap.loadFailed'))
    expect(document.body.querySelector('[data-testid="next-free-port"]')).toBeNull()
    expect(q<HTMLButtonElement>('[data-testid="copy-free-port"]').element.disabled).toBe(true)
    expect(document.body.querySelector('[data-testid="locate-container"]')).toBeNull()
  })
})
