import { afterEach, describe, expect, it, vi } from 'vitest'
import { createPinia } from 'pinia'
import { createMemoryHistory, createRouter } from 'vue-router'
import { DOMWrapper, enableAutoUnmount, flushPromises, mount } from '@vue/test-utils'
import { containerApi } from '@/features/container/api'
import NotifySettings from '@/features/notify/NotifySettings.vue'
import AlertHistory from '@/features/notify/components/AlertHistory.vue'
import * as api from '@/features/notify/api'
import i18n from '@/locales'

const { confirm, error } = vi.hoisted(() => ({
  confirm: vi.fn().mockResolvedValue(false),
  error: vi.fn(),
}))
vi.mock('@/composables/useConfirm', () => ({ useConfirm: () => ({ confirm }) }))
vi.mock('@/composables/useToast', () => ({ useToast: () => ({ success: vi.fn(), error }) }))

enableAutoUnmount(afterEach)
const initialLocale = i18n.global.locale.value
afterEach(() => {
  vi.restoreAllMocks()
  vi.clearAllMocks()
  i18n.global.locale.value = initialLocale
})

const defaults: api.HostAlertRules = {
  cpu_enabled: false, cpu_threshold: 90,
  memory_enabled: false, memory_threshold: 90,
  disk_enabled: false, disk_threshold: 85,
  sustain_minutes: 2, node_offline: false,
}

function testRouter() {
  return createRouter({
    history: createMemoryHistory(),
    routes: [
      { path: '/notify', component: NotifySettings },
      { path: '/containers', name: 'containers', component: { template: '<div />' } },
    ],
  })
}

async function mountSettings(rules?: api.HostAlertRules) {
  const data = { containers: ['web'], all_containers: false, ...(rules && { host_rules: rules }) }
  vi.spyOn(containerApi, 'list').mockResolvedValue([])
  vi.spyOn(api, 'getNotifySettings').mockResolvedValue({ data } as Awaited<ReturnType<typeof api.getNotifySettings>>)
  const save = vi.spyOn(api, 'saveNotifySettings').mockImplementation(async payload =>
    ({ data: payload }) as Awaited<ReturnType<typeof api.saveNotifySettings>>)
  const router = testRouter()
  await router.push('/notify')
  mount({ template: '<router-view />' }, { attachTo: document.body, global: { plugins: [createPinia(), router] } })
  await flushPromises()
  const dialog = new DOMWrapper(document.querySelector<HTMLElement>('[role="dialog"]')!)
  const submit = async () => {
    await dialog.get('[data-testid="save-alerts"]').trigger('click')
    await flushPromises()
  }
  return { dialog, router, save, submit }
}

describe('Host and Worker alert settings', () => {
  it('fills omitted rules with disabled defaults and saves numeric edits without losing container scope', async () => {
    const { dialog, save, submit } = await mountSettings()
    for (const metric of ['cpu', 'memory', 'disk'] as const) {
      const input = dialog.get<HTMLInputElement>(`#${metric}_threshold`)
      expect(input.element.disabled).toBe(true)
      expect(input.element.valueAsNumber).toBe(defaults[`${metric}_threshold`])
      await dialog.get(`#${metric}_enabled`).trigger('click')
      expect(input.element.disabled).toBe(false)
    }
    expect(dialog.get<HTMLInputElement>('#sustain_minutes').element.valueAsNumber).toBe(2)
    expect(dialog.get('#node_offline').attributes('aria-checked')).toBe('false')
    await dialog.get('#cpu_threshold').setValue('76.5')
    await dialog.get('#memory_threshold').setValue('100')
    await dialog.get('#disk_threshold').setValue('1')
    await dialog.get('#sustain_minutes').setValue('60')
    await dialog.get('#node_offline').trigger('click')
    await submit()
    expect(save).toHaveBeenCalledWith(expect.objectContaining({
      containers: ['web'], all_containers: false,
      host_rules: {
        cpu_enabled: true, cpu_threshold: 76.5,
        memory_enabled: true, memory_threshold: 100,
        disk_enabled: true, disk_threshold: 1,
        sustain_minutes: 60, node_offline: true,
      },
    }))
  })

  it('submits complete defaults for older settings without any edits', async () => {
    const { submit, save } = await mountSettings()
    await submit()
    expect(save.mock.calls[0]?.[0].host_rules).toEqual(defaults)
  })

  it('rejects a non-finite threshold even when the resource alert is disabled', async () => {
    const { submit, save } = await mountSettings({ ...defaults, disk_threshold: NaN })
    await submit()
    expect(save).not.toHaveBeenCalled()
    expect(error).toHaveBeenCalledWith(i18n.global.t('notify.invalidHostThreshold', {
      metric: i18n.global.t('notify.hostDisk'),
    }))
  })

  it('guards navigation for a threshold-only edit until the updated rules are saved', async () => {
    const rules = { ...defaults, cpu_enabled: true, cpu_threshold: 70, node_offline: true }
    const { dialog, save, submit, router } = await mountSettings(rules)
    expect(dialog.get<HTMLInputElement>('#cpu_threshold').element.valueAsNumber).toBe(70)
    await dialog.get('#cpu_threshold').setValue('80')
    await router.push('/containers')
    expect(confirm).toHaveBeenCalledWith(expect.objectContaining({ description: i18n.global.t('notify.discard') }))
    expect(router.currentRoute.value.path).toBe('/notify')
    await submit()
    expect(save.mock.calls[0]?.[0].host_rules).toEqual({ ...rules, cpu_threshold: 80 })
    await router.push('/containers')
    expect(confirm).toHaveBeenCalledTimes(1)
    expect(router.currentRoute.value.path).toBe('/containers')
  })

  it.each([
    ['cpu_threshold', '0', 'hostCpu'],
    ['memory_threshold', '101', 'hostMemory'],
    ['disk_threshold', '', 'hostDisk'],
    ['sustain_minutes', '0', ''],
    ['sustain_minutes', '61', ''],
    ['sustain_minutes', '1.5', ''],
  ])('rejects %s = "%s" before submitting', async (field, value, metric) => {
    const { dialog, save, submit } = await mountSettings({
      ...defaults, cpu_enabled: true, memory_enabled: true, disk_enabled: true,
    })
    await dialog.get('#' + field).setValue(value)
    await submit()
    expect(save).not.toHaveBeenCalled()
    expect(error).toHaveBeenCalledWith(metric
      ? i18n.global.t('notify.invalidHostThreshold', { metric: i18n.global.t('notify.' + metric) })
      : i18n.global.t('notify.invalidHostSustain'))
  })
})

const events = [
  ['host_cpu', 'eventHostCpu', 'orange'],
  ['host_memory', 'eventHostMemory', 'orange'],
  ['host_disk', 'eventHostDisk', 'amber'],
  ['node_offline', 'eventNodeOffline', 'red'],
  ['host_recovery', 'eventHostRecovery', 'emerald'],
  ['node_online', 'eventNodeOnline', 'emerald'],
] as const

describe('Host and Worker alert history', () => {
  it.each(['zh-CN', 'en-US'] as const)('localizes badges in %s and limits actions to container alerts', async locale => {
    i18n.global.locale.value = locale
    const data = [...events.map(([event]) => event), 'unhealthy', 'exit_nonzero'].map((event_type, id) => ({
      id, event_type, node_id: 'n1', node_name: 'Worker A',
      // Stale container fields must not make host or node records actionable.
      container_id: event_type === 'exit_nonzero' ? '' : 'cid-' + id,
      container_name: 'web-' + id, title: 'Alert', content: '', status: 'sent', created_at: '',
    }))
    vi.spyOn(api, 'getNotifyHistory').mockResolvedValue({ data } as Awaited<ReturnType<typeof api.getNotifyHistory>>)
    const router = testRouter()
    await router.push('/containers')
    const wrapper = mount(AlertHistory, { global: { plugins: [createPinia(), router] } })
    await flushPromises()
    const badges = wrapper.findAll('[data-slot="badge"]')
    for (const [, key, color] of events) {
      const label = i18n.global.t('notify.' + key)
      expect(badges.find(badge => badge.text() === label)?.classes()).toContain(`text-${color}-600`)
    }
    expect(badges.filter(badge => badge.text() === 'Worker A')).toHaveLength(events.length)
    expect(wrapper.findAll('[data-testid="diagnose-alert"]')).toHaveLength(2)
    const links = wrapper.findAll('a').map(link => new URL(link.attributes('href')!, 'http://localhost').searchParams)
    expect(links.map(query => [query.get('name'), query.get('action')])).toEqual([
      ['web-6', 'locate'], ['web-6', 'logs'], ['web-7', 'locate'], ['web-7', 'logs'],
    ])
  })
})
