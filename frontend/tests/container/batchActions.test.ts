import { afterEach, describe, expect, it, vi } from 'vitest'
import { createPinia } from 'pinia'
import { enableAutoUnmount, flushPromises, mount } from '@vue/test-utils'
import Containers from '@/features/container/Containers.vue'
import ContainerBatchBar from '@/features/container/components/ContainerBatchBar.vue'
import { Checkbox } from '@/components/ui/checkbox'
import { containerApi } from '@/features/container/api'
import { useConfirm } from '@/composables/useConfirm'
import { setTargetNodeId } from '@/features/node/targetNode'
import type { ContainerConfig, ContainerInfo } from '@/features/container/types'

const toast = vi.hoisted(() => ({
  success: vi.fn(),
  warning: vi.fn(),
  error: vi.fn(),
  info: vi.fn(),
}))

vi.mock('@/composables/useToast', () => ({ useToast: () => toast, toast }))
vi.mock('@xterm/xterm', () => ({ Terminal: vi.fn() }))
vi.mock('@/router', () => ({ default: {} }))
vi.mock('vue-router', () => ({ useRoute: () => ({ query: {} }), useRouter: () => ({}) }))

function makeContainer(id: string, name: string, state: ContainerInfo['state']): ContainerInfo {
  return {
    id,
    name,
    image: 'nginx:stable',
    state,
    status: state === 'running' ? 'Up 2m' : 'Exited (0)',
    ports: '',
    memory: '',
    created: '2026-12-25',
  }
}

function makeInspect(id: string, isSelf: boolean): ContainerConfig {
  return {
    revision: 'r1',
    isSelf,
    autoRemove: false,
    id,
    fullId: `${id}0000000000000000000000000000000000000000000000000000`,
    name: id,
    image: 'nginx:stable',
    imageId: 'sha256:1',
    created: '',
    started: '',
    finished: '',
    state: 'running',
    running: true,
    paused: false,
    pid: 1,
    exitCode: 0,
    platform: 'linux',
    hostname: id,
    domainname: '',
    networkMode: 'bridge',
    ports: [],
    dns: [],
    dnsSearch: [],
    extraHosts: [],
    macAddress: '',
    ipAddress: '',
    gateway: '',
    volumes: [],
    workingDir: '',
    readOnly: false,
    env: [],
    cmd: null,
    entrypoint: null,
    user: '',
    tty: false,
    stdin: false,
    restart: 'no',
    restartMaxRetry: 0,
    memory: 0,
    memorySwap: 0,
    memoryRes: 0,
    cpus: 0,
    cpuShares: 0,
    cpusetCpus: '',
    cpusetMems: '',
    cpuPeriod: 0,
    cpuQuota: 0,
    pidsLimit: 0,
    oomKillDisable: false,
    privileged: false,
    capAdd: null,
    capDrop: null,
    securityOpt: [],
    labels: {},
    logDriver: '',
    logOptions: {},
  }
}

enableAutoUnmount(afterEach)
afterEach(() => {
  setTargetNodeId('')
  useConfirm().handleResult(false)
  vi.restoreAllMocks()
  vi.clearAllMocks()
})

describe('Containers batch operations workflow', () => {
  it('excludes panel self container during preflight and requires confirmation before stopping remaining targets', async () => {
    const pinia = createPinia()
    vi.spyOn(containerApi, 'list').mockResolvedValue([
      makeContainer('panel1234567', 'rabbit-panel', 'running'),
      makeContainer('app123456789', 'web-app', 'running'),
    ])
    vi.spyOn(containerApi, 'inspect').mockImplementation(async (id) =>
      makeInspect(id, id === 'panel1234567'),
    )
    const actionSpy = vi.spyOn(containerApi, 'action').mockResolvedValue()

    const wrapper = mount(Containers, {
      shallow: true,
      global: { plugins: [pinia], renderStubDefaultSlot: true },
    })
    await flushPromises()

    const checkboxes = wrapper.findAllComponents(Checkbox)
    for (const cb of checkboxes.slice(1)) {
      cb.vm.$emit('update:modelValue', true)
    }
    await flushPromises()

    const bar = wrapper.findComponent(ContainerBatchBar)
    bar.vm.$emit('action', 'stop')
    await flushPromises()

    const { pending, handleResult } = useConfirm()
    expect(pending.value).not.toBeNull()
    expect(pending.value?.destructive).toBe(true)
    expect(actionSpy).not.toHaveBeenCalled()

    handleResult(true)
    await flushPromises()

    expect(actionSpy).toHaveBeenCalledTimes(1)
    expect(actionSpy).toHaveBeenCalledWith(
      makeInspect('app123456789', false).fullId,
      'stop',
      '',
      { source: 'batch', suppressErrorMessage: true },
    )
    expect(toast.warning).toHaveBeenCalledTimes(1)
  })

  it('cancels destructive batch cleanly with zero Docker action calls when user rejects confirm', async () => {
    const pinia = createPinia()
    vi.spyOn(containerApi, 'list').mockResolvedValue([
      makeContainer('app123456789', 'web-app', 'running'),
    ])
    vi.spyOn(containerApi, 'inspect').mockResolvedValue(makeInspect('app123456789', false))
    const actionSpy = vi.spyOn(containerApi, 'action').mockResolvedValue()

    const wrapper = mount(Containers, {
      shallow: true,
      global: { plugins: [pinia], renderStubDefaultSlot: true },
    })
    await flushPromises()

    wrapper.findAllComponents(Checkbox)[1]!.vm.$emit('update:modelValue', true)
    await flushPromises()

    wrapper.findComponent(ContainerBatchBar).vm.$emit('action', 'remove')
    await flushPromises()

    const { pending, handleResult } = useConfirm()
    expect(pending.value?.destructive).toBe(true)
    handleResult(false)
    await flushPromises()

    expect(actionSpy).not.toHaveBeenCalled()
  })

  it('clears selection when switching target node and blocks stale confirmation submission', async () => {
    const pinia = createPinia()
    vi.spyOn(containerApi, 'list').mockResolvedValue([
      makeContainer('app123456789', 'web-app', 'exited'),
    ])
    const actionSpy = vi.spyOn(containerApi, 'action').mockResolvedValue()

    const wrapper = mount(Containers, {
      shallow: true,
      global: { plugins: [pinia], renderStubDefaultSlot: true },
    })
    await flushPromises()

    wrapper.findAllComponents(Checkbox)[1]!.vm.$emit('update:modelValue', true)
    await flushPromises()
    expect(wrapper.findComponent(ContainerBatchBar).props('selectedCount')).toBe(1)

    wrapper.findComponent(ContainerBatchBar).vm.$emit('action', 'start')
    await flushPromises()

    // Switch node while confirmation is open.
    setTargetNodeId('worker-2')
    await flushPromises()
    expect(wrapper.findComponent(ContainerBatchBar).props('selectedCount')).toBe(0)

    useConfirm().handleResult(true)
    await flushPromises()
    expect(actionSpy).not.toHaveBeenCalled()
  })
})
