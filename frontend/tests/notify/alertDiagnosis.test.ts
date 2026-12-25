import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { reactive } from 'vue'
import { createPinia, setActivePinia } from 'pinia'
import { createMemoryHistory, createRouter } from 'vue-router'
import { enableAutoUnmount, flushPromises, mount } from '@vue/test-utils'
import NotifySettings from '@/features/notify/NotifySettings.vue'
import AgentChatFloat from '@/features/agent/components/AgentChatFloat.vue'
import ConfirmDialog from '@/components/common/ConfirmDialog.vue'
import AlertHistory from '@/features/notify/components/AlertHistory.vue'
import * as notifyApi from '@/features/notify/api'
import type { NotifyAlertRecord } from '@/features/notify/api'
import { containerApi } from '@/features/container/api'
import { nodesApi } from '@/features/node/api'
import { checkAgentConfig, streamDiagnosis } from '@/features/agent/api'
import { useAgentStore } from '@/features/agent/store'
import { getTargetNodeId, setTargetNodeId } from '@/features/node/targetNode'
import type { NodeInfo } from '@/features/node/types'
import i18n from '@/locales'

vi.mock('@/composables/useToast', () => {
  const toast = {
    success: vi.fn(),
    error: vi.fn(),
    warning: vi.fn(),
    info: vi.fn(),
    loading: vi.fn(),
    dismiss: vi.fn(),
  }
  return { useToast: () => toast, toast }
})

vi.mock('@/features/notify/api', async (importOriginal) => {
  const actual = await importOriginal<typeof import('@/features/notify/api')>()
  return {
    ...actual,
    getNotifySettings: vi.fn(),
    getNotifyHistory: vi.fn(),
    clearNotifyHistory: vi.fn(),
  }
})

vi.mock('@/features/agent/api', async (importOriginal) => {
  const actual = await importOriginal<typeof import('@/features/agent/api')>()
  return {
    ...actual,
    checkAgentConfig: vi.fn(),
    streamDiagnosis: vi.fn(),
  }
})

enableAutoUnmount(afterEach)

const nodes: NodeInfo[] = [
  {
    id: 'master-id', name: 'master', address: '', mode: 'master', status: 'online',
    cpu: 0, memory: 0, disk: 0, containers: 0, last_seen: '', labels: {},
  },
  {
    id: 'worker-1', name: 'worker-1', address: '', mode: 'worker', status: 'online',
    cpu: 0, memory: 0, disk: 0, containers: 0, last_seen: '', labels: {},
  },
]

const inspectedConfig = {
  image: 'nginx',
  state: 'running',
  ports: [],
  volumes: [],
} as never

function makeAlert(overrides: Partial<NotifyAlertRecord>): NotifyAlertRecord {
  return {
    id: 1,
    node_id: 'worker-1',
    node_name: 'worker-1',
    container_id: 'cid123',
    container_name: 'web',
    event_type: 'exit_nonzero',
    title: 'Container exited',
    content: 'exit code 137',
    status: 'sent',
    created_at: '2026-01-01T00:00:00Z',
    ...overrides,
  }
}

function createTestRouter() {
  return createRouter({
    history: createMemoryHistory(),
    routes: [
      { name: 'history', path: '/history', component: { template: '<div />' } },
      { name: 'containers', path: '/containers', component: { template: '<div />' } },
    ],
  })
}

async function mountHistory(alerts: NotifyAlertRecord[]) {
  vi.mocked(notifyApi.getNotifyHistory).mockResolvedValue({
    data: alerts,
  } as Awaited<ReturnType<typeof notifyApi.getNotifyHistory>>)
  const pinia = createPinia()
  setActivePinia(pinia)
  const router = createTestRouter()
  await router.push('/history')
  const wrapper = mount(AlertHistory, {
    global: {
      plugins: [pinia, router],
      stubs: { Card: { template: '<div><slot /></div>' } },
    },
  })
  await flushPromises()
  return { wrapper, pinia, router }
}

beforeEach(() => {
  setTargetNodeId('')
  vi.mocked(checkAgentConfig).mockReset()
  vi.mocked(checkAgentConfig).mockResolvedValue({ status: 'ready', unauthorized: false })
  vi.mocked(streamDiagnosis).mockReset()
  vi.mocked(streamDiagnosis).mockImplementation(async (_payload, options) => {
    options.onChunk('diagnosis reply')
  })
})

afterEach(() => {
  vi.restoreAllMocks()
  vi.unstubAllGlobals()
  setTargetNodeId('')
})

describe('AlertHistory AI diagnosis', () => {
  it('renders the diagnose button only for alerts with container info', async () => {
    const { wrapper } = await mountHistory([
      makeAlert({ id: 1, container_id: 'cid123', container_name: 'web' }),
      makeAlert({ id: 2, container_id: '', container_name: 'legacy-web' }),
      makeAlert({ id: 3, container_id: '', container_name: '' }),
    ])

    expect(wrapper.findAll('[data-testid="diagnose-alert"]')).toHaveLength(2)
  })

  it('diagnoses an alert target node without changing the global target node', async () => {
    setTargetNodeId('global-other')
    vi.spyOn(nodesApi, 'list').mockResolvedValue(nodes)
    const inspect = vi.spyOn(containerApi, 'inspect').mockResolvedValue(inspectedConfig)
    const streamLogs = vi.spyOn(containerApi, 'streamLogs').mockImplementation(async (_id, options) => {
      options.onOpen()
      options.onLine('ERROR boom')
    })
    const alert = makeAlert({ id: 7, node_id: 'worker-1', container_id: 'cid123' })
    const { wrapper } = await mountHistory([alert])

    await wrapper.find('[data-testid="diagnose-alert"]').trigger('click')
    await flushPromises()

    expect(inspect).toHaveBeenCalledWith('cid123', 'worker-1', expect.anything())
    expect(streamLogs).toHaveBeenCalledTimes(1)
    expect(streamLogs.mock.calls[0]![0]).toBe('cid123')
    expect(streamDiagnosis).toHaveBeenCalledTimes(1)
    const payload = vi.mocked(streamDiagnosis).mock.calls[0]![0]
    expect(payload.node_id).toBe('worker-1')
    expect(payload.message).toContain('ERROR boom')
    expect(getTargetNodeId()).toBe('global-other')
  })

  it('degrades gracefully when the container is deleted and the node is offline', async () => {
    vi.spyOn(nodesApi, 'list').mockRejectedValue(new Error('node offline'))
    vi.spyOn(containerApi, 'inspect').mockRejectedValue(new Error('container not found'))
    vi.spyOn(containerApi, 'streamLogs').mockRejectedValue(new Error('offline'))
    const alert = makeAlert({
      id: 9,
      node_id: 'worker-1',
      container_id: 'deleted-id',
      container_name: 'web',
      title: 'Container exited',
      content: 'exit code 137',
    })
    const { wrapper, pinia } = await mountHistory([alert])

    await wrapper.find('[data-testid="diagnose-alert"]').trigger('click')
    await flushPromises()

    expect(streamDiagnosis).toHaveBeenCalledTimes(1)
    const payload = vi.mocked(streamDiagnosis).mock.calls[0]![0]
    expect(payload.node_id).toBe('worker-1')
    expect(payload.message).toContain('Container exited')
    expect(payload.message).toContain('exit code 137')
    expect(payload.message).toContain(i18n.global.t('agent.diagnosisInspectUnavailable'))
    expect(payload.message).toContain(i18n.global.t('agent.diagnosisLogsUnavailable'))

    const agentStore = useAgentStore(pinia)
    expect(agentStore.diagnosisStatus).toBe('done')
    expect(agentStore.diagnosisReply).toBe('diagnosis reply')
    expect(agentStore.diagnosisNotices).toContain(i18n.global.t('agent.diagnosisInspectUnavailable'))
    expect(agentStore.diagnosisNotices).toContain(i18n.global.t('agent.diagnosisLogsUnavailable'))
  })

  it('uses container_name only for legacy name-only alerts and never falls back from container_id', async () => {
    vi.spyOn(nodesApi, 'list').mockResolvedValue(nodes)
    const inspect = vi.spyOn(containerApi, 'inspect').mockImplementation(async (containerId) => {
      if (containerId === 'cid-1') throw new Error('lookup failed')
      return inspectedConfig
    })
    const streamLogs = vi.spyOn(containerApi, 'streamLogs').mockImplementation(async (containerId, options) => {
      if (containerId === 'cid-1') throw new Error('lookup failed')
      options.onOpen()
      options.onLine('INFO ok')
    })
    const { wrapper } = await mountHistory([
      makeAlert({ id: 11, container_id: '', container_name: 'legacy-web' }),
      makeAlert({ id: 12, container_id: 'cid-1', container_name: 'web' }),
    ])

    const buttons = wrapper.findAll('[data-testid="diagnose-alert"]')
    expect(buttons).toHaveLength(2)

    await buttons[0]!.trigger('click')
    await flushPromises()
    expect(inspect.mock.calls[0]![0]).toBe('legacy-web')
    expect(streamLogs.mock.calls[0]![0]).toBe('legacy-web')

    await buttons[1]!.trigger('click')
    await flushPromises()

    expect(inspect.mock.calls.map((call) => call[0])).toEqual(['legacy-web', 'cid-1'])
    expect(streamLogs.mock.calls.map((call) => call[0])).toEqual(['legacy-web', 'cid-1'])
    expect(inspect.mock.calls.some((call) => call[0] === 'web')).toBe(false)
    expect(streamLogs.mock.calls.some((call) => call[0] === 'web')).toBe(false)
    expect(streamDiagnosis).toHaveBeenCalledTimes(2)
  })

  it('keeps dirty notification settings under the diagnosis portal and guards navigation', async () => {
    vi.mocked(notifyApi.getNotifySettings).mockResolvedValue({
      data: { containers: [], has_token: false },
    } as Awaited<ReturnType<typeof notifyApi.getNotifySettings>>)
    vi.mocked(notifyApi.getNotifyHistory).mockResolvedValue({
      data: [makeAlert({ id: 22 })],
    } as Awaited<ReturnType<typeof notifyApi.getNotifyHistory>>)
    vi.spyOn(containerApi, 'list').mockResolvedValue([])
    vi.spyOn(nodesApi, 'list').mockResolvedValue(nodes)
    vi.spyOn(containerApi, 'inspect').mockResolvedValue(inspectedConfig)
    vi.spyOn(containerApi, 'streamLogs').mockResolvedValue(undefined)
    vi.stubGlobal('fetch', vi.fn(async () => Response.json([])))

    const router = createTestRouter()
    router.addRoute({ name: 'notify', path: '/notify', component: NotifySettings })
    router.addRoute({ name: 'agentSettings', path: '/agent', component: { template: '<div />' } })
    await router.push('/notify')
    const wrapper = mount({
      components: { AgentChatFloat, ConfirmDialog },
      template: '<main><router-view /><AgentChatFloat /><ConfirmDialog /></main>',
    }, { attachTo: document.body, global: { plugins: [createPinia(), router, i18n] } })
    await flushPromises()

    const settings = document.querySelector<HTMLElement>('[role="dialog"]')!
    expect(wrapper.element.contains(settings)).toBe(false)
    const diagnosis = () => document.querySelector<HTMLElement>('[data-testid="diagnosis-dialog"]')
    const confirmation = () => document.querySelector<HTMLElement>('[role="alertdialog"]')
    const token = () => settings.querySelector<HTMLInputElement>('input[type="password"]')!
    const control = (root: HTMLElement, selector: string, label: string) => {
      const element = Array.from(root.querySelectorAll<HTMLElement>(selector))
        .find((item) => item.textContent?.trim() === label)
      if (!element) throw new Error('Missing control: ' + label)
      return element
    }
    const selectTab = async (key: 'notify.alerts' | 'notify.history') => {
      const tab = control(settings, '[role="tab"]', i18n.global.t(key))
      tab.dispatchEvent(new MouseEvent('mousedown', { bubbles: true, button: 0 }))
      await flushPromises()
      expect(tab.getAttribute('aria-selected')).toBe('true')
    }
    const openDiagnosis = async () => {
      await selectTab('notify.history')
      settings.querySelector<HTMLButtonElement>('[data-testid="diagnose-alert"]')!.click()
      await flushPromises()
      expect(document.querySelectorAll('[role="dialog"][data-state="open"]')).toHaveLength(2)
      expect(diagnosis()?.getAttribute('role')).toBe('dialog')
      expect(diagnosis()?.className).toContain('z-[55]')
      expect(
        Array.from(document.querySelectorAll('[data-slot="dialog-overlay"]')).some((el) =>
          el.className.includes('z-[55]'),
        ),
      ).toBe(true)
      expect(wrapper.element.contains(diagnosis())).toBe(false)
    }
    const expectDirtySettings = async () => {
      await flushPromises()
      expect(diagnosis()).toBeNull()
      expect(confirmation()).toBeNull()
      expect(settings.isConnected).toBe(true)
      expect(settings.getAttribute('data-state')).toBe('open')
      expect(control(settings, '[role="tab"]', i18n.global.t('notify.history'))
        .getAttribute('aria-selected')).toBe('true')
      await selectTab('notify.alerts')
      expect(token().value).toBe('unsaved-notify-value')
    }

    token().value = 'unsaved-notify-value'
    token().dispatchEvent(new Event('input', { bubbles: true }))
    await openDiagnosis()
    expect(diagnosis()?.textContent).toContain('diagnosis reply')
    diagnosis()!.querySelector<HTMLButtonElement>('[data-slot="dialog-close"]')!.click()
    await expectDirtySettings()

    await openDiagnosis()
    diagnosis()!.dispatchEvent(new KeyboardEvent('keydown', {
      key: 'Escape', code: 'Escape', bubbles: true, cancelable: true,
    }))
    await expectDirtySettings()

    vi.mocked(checkAgentConfig).mockResolvedValue({ status: 'incomplete', unauthorized: false })
    for (const choice of ['common.cancel', 'common.confirm'] as const) {
      await openDiagnosis()
      control(diagnosis()!, 'button', i18n.global.t('agent.goSettings')).click()
      await flushPromises()
      expect(confirmation()?.textContent).toContain(i18n.global.t('notify.discard'))
      expect(router.currentRoute.value.name).toBe('notify')
      control(confirmation()!, 'button', i18n.global.t(choice)).click()
      await flushPromises()
      if (choice === 'common.cancel') {
        expect(router.currentRoute.value.name).toBe('notify')
        await expectDirtySettings()
      }
    }
    expect(router.currentRoute.value.name).toBe('agentSettings')
    expect(settings.isConnected).toBe(false)
    expect(confirmation()).toBeNull()
  })

  it('preserves parent form and reactive state when diagnosis opens', async () => {
    vi.spyOn(nodesApi, 'list').mockResolvedValue(nodes)
    vi.spyOn(containerApi, 'inspect').mockResolvedValue(inspectedConfig)
    vi.spyOn(containerApi, 'streamLogs').mockImplementation(async (_id, options) => {
      options.onOpen()
      options.onLine('INFO ok')
    })
    vi.mocked(notifyApi.getNotifyHistory).mockResolvedValue({
      data: [makeAlert({ id: 21 })],
    } as Awaited<ReturnType<typeof notifyApi.getNotifyHistory>>)
    const pinia = createPinia()
    setActivePinia(pinia)
    const router = createTestRouter()
    await router.push('/history')

    const Parent = {
      components: { AlertHistory },
      setup() {
        const form = reactive({ note: 'keep me' })
        return { form }
      },
      template: '<div><input data-testid="parent-note" v-model="form.note" /><AlertHistory /></div>',
    }
    const wrapper = mount(Parent, {
      global: {
        plugins: [pinia, router],
        stubs: { Card: { template: '<div><slot /></div>' } },
      },
    })
    await flushPromises()

    const input = wrapper.find('[data-testid="parent-note"]')
    await input.setValue('edited note')
    await wrapper.find('[data-testid="diagnose-alert"]').trigger('click')
    await flushPromises()

    expect(wrapper.find('[data-testid="parent-note"]').element instanceof HTMLInputElement).toBe(true)
    expect((wrapper.find('[data-testid="parent-note"]').element as HTMLInputElement).value).toBe('edited note')
    expect((wrapper.vm as unknown as { form: { note: string } }).form.note).toBe('edited note')
    expect(streamDiagnosis).toHaveBeenCalledTimes(1)
    expect(useAgentStore(pinia).diagnosisOpen).toBe(true)
  })
})
