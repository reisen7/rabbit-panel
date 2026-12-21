import { afterEach, describe, expect, it, vi } from 'vitest'
import { enableAutoUnmount, flushPromises, mount } from '@vue/test-utils'
import { buildSaveRequest, makeDraft, mergeEnv, planChanges } from '@/features/container/config'
import { useI18n } from '@/composables/useI18n'
import { containerApi } from '@/features/container/api'
import ContainerConfig from '@/features/container/components/ContainerConfig.vue'
import RecreateContainerDialog from '@/features/container/components/RecreateContainerDialog.vue'
import cases from '../../../backend/model/container/testdata/container_changes.json'
import type { ContainerChanges, ContainerConfig as ContainerConfigData } from '@/features/container/types'

vi.mock('@/router', () => ({ default: {} }))
enableAutoUnmount(afterEach)
afterEach(() => vi.restoreAllMocks())

function fixture(): Parameters<typeof makeDraft>[0] {
  return {
    fullId: 'full-id', name: 'web', revision: 'v1', isSelf: false, autoRemove: false, image: 'web:1', hostname: 'app',
    networkMode: 'frontend', ports: [{ container: '53/udp', host: '5353', hostIP: '127.0.0.1' }],
    volumes: [{ host: '/srv/www', container: '/data', mode: 'ro', original: '/data' }],
    env: [{ key: 'A', value: 'hidden' }], memory: 64, cpus: 1, restart: 'on-failure',
    privileged: true, user: '', capAdd: null, capDrop: ['ALL'], cmd: ['echo', 'a b'],
    entrypoint: null, workingDir: '/',
  }
}

describe('container configuration', () => {
  it('normalizes null Docker arrays without marking untouched fields dirty', () => {
    const c = fixture()
    const d = makeDraft(c)
    expect(planChanges(c, d).rows).toEqual([])
    d.name = 'web-2'
    d.memory = 128
    d.restart = 'always'
    expect(planChanges(c, d)).toMatchObject({
      recreate: false, blocked: false, error: '', changes: { name: 'web-2', memory: 128, restart: 'always' },
    })
  })

  it('classifies removing limits as structural and protects the panel', () => {
    const c = fixture()
    c.isSelf = true
    const d = makeDraft(c)
    d.cpus = 0.5
    expect(planChanges(c, d).blocked).toBe(false)
    d.cpus = 0
    expect(planChanges(c, d)).toMatchObject({ recreate: true, blocked: true })
    d.cpus = 1
    d.memory = 0
    expect(planChanges(c, d).blocked).toBe(true)
  })

  it('retains the source snapshot when changing port protocol or volume mode', () => {
    const c = fixture()
    const d = makeDraft(c)
    d.ports[0]!.protocol = 'tcp'
    d.volumes[0]!.mode = 'rw'
    d.privileged = false
    d.capDrop = ''
    const p = planChanges(c, d)
    expect(p.recreate).toBe(true)
    expect(p.changes).toEqual({
      ports: [{ hostIP: '127.0.0.1', host: '5353', container: '53/tcp' }],
      volumes: [{ ...c.volumes[0], mode: 'rw' }], privileged: false, capDrop: [],
    })
    expect(c.volumes[0]!.mode).toBe('ro')
    expect(c.ports[0]!.container).toBe('53/udp')
  })

  it('merges variables atomically, retaining equals signs and hiding values in the diff', () => {
    const c = fixture()
    const d = makeDraft(c)
    expect(mergeEnv(d.env, 'A=changed\nbad')).toBeNull()
    expect(d.env).toEqual(c.env)
    d.env = mergeEnv(d.env, 'A=new=secret\r\n# note\r\nB=')!
    expect(d.env).toEqual([{ key: 'A', value: 'new=secret' }, { key: 'B', value: '' }])
    const p = planChanges(c, d)
    expect(JSON.stringify(p.rows)).not.toMatch(/hidden|secret/)
    expect(p.rows[0]?.after).toContain('A')
    d.env = []
    expect(planChanges(c, d).changes).toEqual({ env: [] })
  })

  it('preserves argument boundaries and rejects invalid JSON, ports and mounts', () => {
    const c = fixture()
    const d = makeDraft(c)
    d.cmd = '["echo", "a b", ""]'
    expect(planChanges(c, d).changes.cmd).toEqual(['echo', 'a b', ''])
    d.cmd = '[1]'
    expect(planChanges(c, d).error).toBe('invalidArgs')
    d.cmd = '[]'
    d.ports[0]!.host = '65536'
    expect(planChanges(c, d).error).toBe('invalidPort')
    d.network = 'host'
    expect(planChanges(c, d).error).toBe('noPorts')
    d.ports = []
    d.volumes[0]!.container = 'relative'
    expect(planChanges(c, d).error).toBe('invalidVolume')
  })
})

describe('recreation contract shared with Go', () => {
  it.each(cases)('$name', ({ changes, requiresRecreation }) => {
    const original = fixture()
    const edited = { ...original, ...changes }
    const patch: ContainerChanges = changes
    if (patch.network !== undefined) edited.networkMode = patch.network

    const plan = planChanges(original, makeDraft(edited))
    expect(plan.error).toBe('')
    expect(plan.changes).toEqual(changes)
    expect(plan.recreate).toBe(requiresRecreation)
    expect(buildSaveRequest(original, plan)).toEqual({
      container_id: 'full-id', revision: 'v1', changes, confirm_recreate: requiresRecreation,
    })
  })
})

describe('editor safeguards', () => {
  it('omits recreation checks from older Worker requests when support is unknown', () => {
    const original = fixture()
    const draft = makeDraft(original)
    draft.image = 'web:2'
    const plan = planChanges(original, draft)
    expect(buildSaveRequest(original, plan, { health_timeout_seconds: 30, stability_seconds: 5 })).toEqual({
      container_id: 'full-id', revision: 'v1', changes: { image: 'web:2' }, confirm_recreate: true,
    })
  })

  it('treats a blank number input as invalid rather than a request to remove limits', () => {
    const original = fixture()
    const draft = makeDraft(original)
    Object.assign(draft, { memory: '' })
    expect(planChanges(original, draft).error).toBe('invalidResource')
  })

  it('blocks changes with no revision and restricts auto-remove to live updates', () => {
    const original = fixture()
    const draft = makeDraft(original)
    draft.name = 'web-2'
    expect(planChanges({ ...original, revision: '' }, draft).blocked).toBe(true)
    original.autoRemove = true
    expect(planChanges(original, draft).blocked).toBe(false)
    draft.image = 'web:2'
    expect(planChanges(original, draft).blocked).toBe(true)
  })
})

describe('recreation confirmation', () => {
  it.each([
    { health: true, running: true, defaultSeconds: '60', invalid: '121', seconds: '30', field: 'health_timeout_seconds' },
    { health: false, running: true, defaultSeconds: '3', invalid: '1.5', seconds: '10', field: 'stability_seconds' },
    { health: true, running: false, defaultSeconds: '', invalid: '', seconds: '', field: '' },
  ])('validates and submits the appropriate check with running=$running, health=$health', async (tc) => {
    const { t } = useI18n()
    const initial = { ...fixture(), id: 'short-id', running: tc.running, has_healthcheck: tc.health }
    const inspect = vi.spyOn(containerApi, 'inspect').mockResolvedValue(initial as ContainerConfigData)
    const save = vi.spyOn(containerApi, 'saveConfig').mockResolvedValue({ container_id: 'new', recreated: true })
    const wrapper = mount(ContainerConfig, {
      props: { containerId: 'short-id', containerName: 'web', visible: true, nodeId: 'row-worker' },
      global: {
        stubs: {
          Dialog: { props: ['open'], template: '<div v-if="open"><slot /></div>' },
          DialogContent: true, DialogDescription: true, DialogTitle: true,
        },
        renderStubDefaultSlot: true,
      },
    })
    await flushPromises()
    expect(inspect).toHaveBeenCalledWith('short-id', 'row-worker')
    const hostname = wrapper.findAll('input').find(input => input.element.value === initial.hostname)!
    await hostname.setValue('app-2')
    await flushPromises()
    await wrapper.findAll('button').find(button => button.text() === t('common.save'))!.trigger('click')
    const dialog = wrapper.findComponent(RecreateContainerDialog)
    const confirm = dialog.findAll('button').find(button => button.text() === t('config.confirm'))!
    if (tc.running) {
      const input = dialog.get('input[type="number"]')
      expect(input.element.value).toBe(tc.defaultSeconds)
      await input.setValue(tc.invalid)
      await flushPromises()
      expect(confirm.element.disabled).toBe(true)
      await dialog.findAll('button').find(button => button.text() === t('config.seconds', { seconds: tc.seconds }))!.trigger('click')
      expect(confirm.element.disabled).toBe(false)
    } else {
      expect(dialog.find('input[type="number"]').exists()).toBe(false)
    }
    await confirm.trigger('click')
    await flushPromises()
    expect(save).toHaveBeenCalledWith({
      container_id: 'full-id', revision: 'v1', confirm_recreate: true, changes: { hostname: 'app-2' },
      ...(tc.field ? { [tc.field]: Number(tc.seconds) } : {}),
    }, 'row-worker')
  })

  it('omits custom recreation checks for older Workers that do not report healthcheck support', async () => {
    const { t } = useI18n()
    const initial = { ...fixture(), id: 'short-id', running: true, has_healthcheck: undefined }
    vi.spyOn(containerApi, 'inspect').mockResolvedValue(initial as ContainerConfigData)
    const save = vi.spyOn(containerApi, 'saveConfig').mockResolvedValue({ container_id: 'new', recreated: true })
    const wrapper = mount(ContainerConfig, {
      props: { containerId: 'short-id', containerName: 'web', visible: true, nodeId: 'row-worker' },
      global: {
        stubs: {
          Dialog: { props: ['open'], template: '<div v-if="open"><slot /></div>' },
          DialogContent: true, DialogDescription: true, DialogTitle: true,
        },
        renderStubDefaultSlot: true,
      },
    })
    await flushPromises()
    const image = wrapper.findAll('input').find(input => input.element.value === initial.image)!
    await image.setValue('web:2')
    await flushPromises()
    await wrapper.findAll('button').find(button => button.text() === t('common.save'))!.trigger('click')
    const dialog = wrapper.findComponent(RecreateContainerDialog)
    expect(dialog.text()).toContain(t('config.oldWorkerChecks'))
    expect(dialog.find('input[type="number"]').exists()).toBe(false)
    const confirm = dialog.findAll('button').find(button => button.text() === t('config.confirm'))!
    expect(confirm.element.disabled).toBe(false)
    await confirm.trigger('click')
    await flushPromises()
    expect(save).toHaveBeenCalledWith({
      container_id: 'full-id', revision: 'v1', confirm_recreate: true, changes: { image: 'web:2' },
    }, 'row-worker')
    const body = save.mock.calls[0]![0]
    expect('health_timeout_seconds' in body).toBe(false)
    expect('stability_seconds' in body).toBe(false)
  })

  it('shows the target node name and short id in the overview config dialog', async () => {
    const { t } = useI18n()
    const initial = { ...fixture(), id: 'a1b2c3d4e5f6', running: false, has_healthcheck: true }
    vi.spyOn(containerApi, 'inspect').mockResolvedValue(initial as ContainerConfigData)
    const wrapper = mount(ContainerConfig, {
      props: { containerId: 'a1b2c3d4e5f6', containerName: 'web', visible: true, nodeId: 'worker-1', nodeName: 'Edge Node' },
      global: {
        stubs: {
          Dialog: { props: ['open'], template: '<div v-if="open"><slot /></div>' },
          DialogContent: true, DialogDescription: true, DialogTitle: true,
        },
        renderStubDefaultSlot: true,
      },
    })
    await flushPromises()
    expect(wrapper.text()).toContain('Edge Node')
    expect(wrapper.text()).toContain('a1b2c3d4e5f6')
    expect(wrapper.text()).toContain(t('container.targetInfo', { node: 'Edge Node', id: 'a1b2c3d4e5f6' }))
  })

  it.each([true, false])('submits both health timeout and stability period when changing image (health=%s)', async hasHealthcheck => {
    const { t } = useI18n()
    const initial = { ...fixture(), id: 'short-id', running: true, has_healthcheck: hasHealthcheck }
    vi.spyOn(containerApi, 'inspect').mockResolvedValue(initial as ContainerConfigData)
    const save = vi.spyOn(containerApi, 'saveConfig').mockResolvedValue({ container_id: 'new', recreated: true })
    const wrapper = mount(ContainerConfig, {
      props: { containerId: 'short-id', containerName: 'web', visible: true, nodeId: 'row-worker' },
      global: {
        stubs: {
          Dialog: { props: ['open'], template: '<div v-if="open"><slot /></div>' },
          DialogContent: true, DialogDescription: true, DialogTitle: true,
        },
        renderStubDefaultSlot: true,
      },
    })
    await flushPromises()
    const image = wrapper.findAll('input').find(input => input.element.value === initial.image)!
    await image.setValue('web:2')
    await flushPromises()
    await wrapper.findAll('button').find(button => button.text() === t('common.save'))!.trigger('click')
    const dialog = wrapper.findComponent(RecreateContainerDialog)
    expect(dialog.text()).toContain(t('config.imageHealthTip'))
    const health = dialog.get(`input[aria-label="${t('config.healthTimeout')}"]`)
    const stability = dialog.get(`input[aria-label="${t('config.stabilityPeriodNoHealth')}"]`)
    expect(health.element.value).toBe('60')
    expect(stability.element.value).toBe('3')
    await health.setValue('45')
    await stability.setValue('12')
    await flushPromises()
    const confirm = dialog.findAll('button').find(button => button.text() === t('config.confirm'))!
    expect(confirm.element.disabled).toBe(false)
    await confirm.trigger('click')
    await flushPromises()
    expect(save).toHaveBeenCalledWith({
      container_id: 'full-id', revision: 'v1', confirm_recreate: true, changes: { image: 'web:2' },
      health_timeout_seconds: 45, stability_seconds: 12,
    }, 'row-worker')
  })
})
