import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { enableAutoUnmount, flushPromises, mount } from '@vue/test-utils'
import request from '@/utils/request'
import { containerApi } from '@/features/container/api'
import ContainerConfig from '@/features/container/components/ContainerConfig.vue'
import { useI18n } from '@/composables/useI18n'
import { useConfirm } from '@/composables/useConfirm'
import type { ContainerConfig as ContainerConfigData } from '@/features/container/types'

const handleUnauthorizedMock = vi.hoisted(() => vi.fn())

vi.mock('@/utils/request', () => ({
  default: { get: vi.fn(), post: vi.fn() },
  getErrorMessage: vi.fn(() => ''),
  handleUnauthorized: handleUnauthorizedMock,
}))
vi.mock('@/router', () => ({ default: {} }))

enableAutoUnmount(afterEach)

beforeEach(() => {
  vi.resetAllMocks()
})

afterEach(() => {
  vi.restoreAllMocks()
  useConfirm().handleResult(false)
})

function axiosError(status: number, data: unknown) {
  return {
    isAxiosError: true,
    message: `Request failed with status code ${status}`,
    response: { status, data },
  }
}

function configFixture(overrides: Partial<ContainerConfigData> = {}): ContainerConfigData {
  return {
    id: 'abc123456789', fullId: 'abc123456789ffff', name: 'web', revision: 'v1', isSelf: false,
    autoRemove: false, image: 'nginx:latest', hostname: 'app', networkMode: 'bridge',
    ports: [], volumes: [], env: [], workingDir: '/', readOnly: false, user: '',
    cmd: null, entrypoint: null, memory: 0, cpus: 0, restart: 'no', privileged: false,
    capAdd: null, capDrop: null, created: '', started: '', finished: '', state: 'running',
    running: true, paused: false, pid: 1, exitCode: 0, platform: 'linux', domainname: '',
    dns: [], dnsSearch: [], extraHosts: [], macAddress: '', ipAddress: '', gateway: '',
    tty: false, stdin: false, restartMaxRetry: 0, memorySwap: 0, memoryRes: 0, cpuShares: 0,
    cpusetCpus: '', cpusetMems: '', cpuPeriod: 0, cpuQuota: 0, pidsLimit: 0,
    oomKillDisable: false, labels: {}, logDriver: '', logOptions: {},
    ...overrides,
  } as ContainerConfigData
}

function mountConfig(overrides: Partial<{
  visible: boolean
  containerId: string
  nodeId: string
}> = {}) {
  return mount(ContainerConfig, {
    props: {
      containerId: 'abc123456789',
      containerName: 'web',
      visible: true,
      nodeId: 'worker-1',
      ...overrides,
    },
    global: {
      stubs: {
        Dialog: { props: ['open'], template: '<div v-if="open"><slot /></div>' },
        DialogContent: true,
        DialogDescription: true,
        DialogTitle: true,
      },
      renderStubDefaultSlot: true,
    },
  })
}

async function switchTab(wrapper: ReturnType<typeof mountConfig>, label: string) {
  const tab = wrapper.findAll('[role="tab"]').find(candidate => candidate.text() === label)
  if (!tab) throw new Error(`tab not found: ${label}`)
  await tab.trigger('keydown', { key: 'Enter' })
  await flushPromises()
}

describe('containerApi.processes', () => {
  it('requests top processes for the container and node', async () => {
    const data = { titles: ['PID', 'COMMAND'], processes: [['1', 'nginx']] }
    vi.mocked(request.get).mockResolvedValue({ data } as never)
    const controller = new AbortController()

    const result = await containerApi.processes('abc123', 'worker-2', controller.signal)

    expect(result).toEqual(data)
    expect(request.get).toHaveBeenCalledWith('/containers/processes', {
      params: { id: 'abc123' },
      headers: { 'X-Target-Node': 'worker-2' },
      signal: controller.signal,
      suppressErrorMessage: true,
    })
  })

  it('handles unauthorized process responses', async () => {
    vi.mocked(request.get).mockRejectedValueOnce(axiosError(401, { error: 'expired' }))

    await expect(containerApi.processes('abc123')).rejects.toBeTruthy()
    expect(handleUnauthorizedMock).toHaveBeenCalledOnce()
  })
})

describe('container configuration process tab', () => {
  it('lazy-loads processes only when the tab is opened and filters rows', async () => {
    vi.spyOn(containerApi, 'inspect').mockResolvedValue(configFixture())
    const processesSpy = vi.spyOn(containerApi, 'processes').mockResolvedValue({
      titles: ['PID', 'COMMAND'],
      processes: [
        ['1', 'nginx -g daemon off;'],
        ['42', 'sh'],
      ],
    })
    const { t } = useI18n()
    const wrapper = mountConfig()
    await flushPromises()

    expect(processesSpy).not.toHaveBeenCalled()

    await switchTab(wrapper, t('config.processes'))
    expect(processesSpy).toHaveBeenCalledWith('abc123456789', 'worker-1', expect.any(AbortSignal))
    expect(wrapper.text()).toContain(t('config.processesCount', { count: 2 }))
    expect(wrapper.text()).toContain('nginx -g daemon off;')
    expect(wrapper.text()).toContain('sh')

    const filter = wrapper.get(`input[placeholder="${t('config.processesFilter')}"]`)
    await filter.setValue('nginx')
    await flushPromises()
    expect(wrapper.text()).toContain(t('config.processesCount', { count: 1 }))
    expect(wrapper.text()).toContain('nginx -g daemon off;')
    expect(wrapper.find('tbody').text()).not.toContain('sh')
  })

  it('refreshes processes without enabling save or prompting to discard changes', async () => {
    vi.spyOn(containerApi, 'inspect').mockResolvedValue(configFixture())
    const processesSpy = vi.spyOn(containerApi, 'processes').mockResolvedValue({
      titles: ['PID', 'COMMAND'],
      processes: [['1', 'nginx']],
    })
    const { t } = useI18n()
    const wrapper = mountConfig()
    await flushPromises()

    await switchTab(wrapper, t('config.processes'))
    const refresh = wrapper.findAll('button').find(button => button.text() === t('common.refresh'))
    expect(refresh).toBeTruthy()
    await refresh!.trigger('click')
    await flushPromises()

    expect(processesSpy).toHaveBeenCalledTimes(2)
    const save = wrapper.findAll('button').find(button => button.text() === t('common.save'))
    expect(save!.element.disabled).toBe(true)

    const cancel = wrapper.findAll('button').find(button => button.text() === t('common.cancel'))
    await cancel!.trigger('click')
    await flushPromises()
    expect(wrapper.emitted('update:visible')).toContainEqual([false])
    expect(useConfirm().pending.value).toBeNull()
  })

  it('shows a not-running notice when Docker reports a conflict', async () => {
    vi.spyOn(containerApi, 'inspect').mockResolvedValue(configFixture({ running: false }))
    vi.spyOn(containerApi, 'processes').mockRejectedValue(axiosError(409, { error: 'container is not running' }))
    const { t } = useI18n()
    const wrapper = mountConfig()
    await flushPromises()

    await switchTab(wrapper, t('config.processes'))
    expect(wrapper.text()).toContain(t('config.processesNotRunning'))
    expect(wrapper.text()).not.toContain(t('config.processesLoadFailed'))
  })

  it('shows a generic load failure notice for other errors', async () => {
    vi.spyOn(containerApi, 'inspect').mockResolvedValue(configFixture())
    vi.spyOn(containerApi, 'processes').mockRejectedValue(axiosError(500, { error: 'daemon error' }))
    const { t } = useI18n()
    const wrapper = mountConfig()
    await flushPromises()

    await switchTab(wrapper, t('config.processes'))
    expect(wrapper.text()).toContain(t('config.processesLoadFailed'))
  })

  it('resets to basic info and clears process state when the container changes', async () => {
    vi.spyOn(containerApi, 'inspect').mockResolvedValue(configFixture())
    const processesSpy = vi.spyOn(containerApi, 'processes').mockResolvedValue({
      titles: ['PID', 'COMMAND'],
      processes: [['1', 'nginx']],
    })
    const { t } = useI18n()
    const wrapper = mountConfig()
    await flushPromises()
    await switchTab(wrapper, t('config.processes'))
    expect(processesSpy).toHaveBeenCalledTimes(1)

    await wrapper.setProps({ containerId: 'other123456789', nodeId: 'worker-2' })
    await flushPromises()

    const activeTab = wrapper.find('[role="tab"][data-state="active"]')
    expect(activeTab.text()).toBe(t('config.basicInfo'))
    expect(processesSpy).toHaveBeenCalledTimes(1)
  })
})
