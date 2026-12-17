import { afterEach, beforeAll, afterAll, describe, it, expect, vi } from 'vitest'
import { DOMWrapper, enableAutoUnmount, flushPromises, mount } from '@vue/test-utils'
import { createMemoryHistory, createRouter } from 'vue-router'
import { getNotifyHistory, getNotifySettings, saveNotifySettings } from '@/features/notify/api'
import { createPinia } from 'pinia'
import { useNodesStore } from '@/features/node/store'
import TaskEditor from '@/features/schedule/components/TaskEditor.vue'
import Schedules from '@/features/schedule/Schedules.vue'
import { schedules } from '@/features/schedule/api'
import type { Task } from '@/features/schedule/types'

const confirm = vi.hoisted(() => vi.fn())
vi.mock('@/composables/useConfirm', () => ({ useConfirm: () => ({ confirm }) }))
vi.mock('@/features/schedule/api', () => ({
  schedules: { list: vi.fn(), run: vi.fn(), toggle: vi.fn(), history: vi.fn(), save: vi.fn(), preview: vi.fn() },
}))
vi.mock('@/features/notify/api', () => ({
  getNotifySettings: vi.fn(async () => ({ data: { enabled: false, containers: [] } })),
  saveNotifySettings: vi.fn(async data => ({ data })),
  getNotifyHistory: vi.fn(async () => ({ data: [] })),
  clearNotifyHistory: vi.fn(), testNotify: vi.fn(), errorText: (_: unknown, fallback: string) => fallback,
}))
vi.mock('@/features/container/api', () => ({
  containerApi: { list: async () => [
    { name: 'web', id: 'aaaaaaaaaaaa' },
    { name: 'Redis', id: '012345abcdef' },
    { name: 'worker-redis', id: '9876543210ff' },
  ] },
}))
vi.mock('@/features/node/api', () => ({ nodesApi: {} }))

// Reka scrolls the highlighted suggestion into view; jsdom has no layout.
const originalScroll = HTMLElement.prototype.scrollIntoView
beforeAll(() => { HTMLElement.prototype.scrollIntoView = vi.fn() })
afterAll(() => { HTMLElement.prototype.scrollIntoView = originalScroll })
enableAutoUnmount(afterEach)
afterEach(() => { vi.resetAllMocks(); vi.useRealTimers() })
const task: Task = {
  id: 1, revision: 2, name: 'Daily', action: 'check', enabled: true,
  containerName: 'web', containerId: 'a'.repeat(64), cron: '0 3 * * *', timezone: 'UTC',
  nextAt: 1000, lastStatus: '', lastAt: 0,
}

const operation: Task = { ...task, id: 2, name: 'Restart web', action: 'restart' }

function render() {
  const router = createRouter({
    history: createMemoryHistory(),
    routes: [{ path: '/', component: Schedules }],
  })
  const pinia = createPinia()
  const wrapper = mount(Schedules, { global: { plugins: [pinia, router] }, attachTo: document.body })
  return { wrapper, nodes: useNodesStore(pinia), router }
}

function targetInput() {
  return new DOMWrapper(document.querySelector<HTMLInputElement>('#task-target')!)
}

function targetOptions() {
  return new DOMWrapper(document.querySelector('[role="listbox"]')!).findAll('[role="option"]:not([aria-disabled="true"])')
}

async function chooseTarget() {
  await targetInput().trigger('click')
  await flushPromises()
  await targetOptions()[0]!.trigger('click')
  await flushPromises()
}

async function choose(id: string, index: number) {
  const trigger = new DOMWrapper(document.querySelector('#task-' + id)!)
  expect(trigger.attributes('data-slot')).toBe('select-trigger')
  await trigger.trigger('keydown', { key: 'Enter' })
  await flushPromises()
  const menu = new DOMWrapper(document.querySelector('[data-slot="select-content"]')!)
  await menu.findAll('[role="option"]')[index]!.trigger('keydown', { key: 'Enter' })
  await flushPromises()
}

function dialog() {
  return new DOMWrapper(document.querySelector<HTMLElement>('[role="dialog"]')!)
}

async function switchTab(name: 'alerts' | 'checks' | 'history') {
  const tabs = dialog().findAll('[role="tab"]')
  await tabs[{ alerts: 0, checks: 1, history: 2 }[name]]!.trigger('keydown', { key: 'Enter' })
  await flushPromises()
}

async function newChecks() {
  vi.mocked(schedules.list).mockResolvedValue([])
  vi.mocked(schedules.preview).mockResolvedValue(1800000000)
  const { wrapper, nodes } = render()
  await flushPromises()
  await wrapper.get('[data-testid="open-notifications"]').trigger('click')
  await flushPromises()
  await switchTab('checks')
  await dialog().get('[data-testid="new-check"]').trigger('click')
  await flushPromises()
  const form = new DOMWrapper(document.querySelector('form')!)
  await form.get('input').setValue('Daily')
  await vi.waitFor(() => expect(form.find('code').exists()).toBe(true))
  return { nodes, form }
}

describe('scheduled tasks', () => {
  it('separates existing inspections from operations and preserves their history and toggle', async () => {
    vi.mocked(schedules.list).mockResolvedValue([task, operation])
    vi.mocked(schedules.history).mockResolvedValue([])
    const { wrapper } = render()
    await flushPromises()
    expect(wrapper.findAll('article')).toHaveLength(1)
    expect(wrapper.text()).toContain(operation.name)
    expect(getNotifySettings).not.toHaveBeenCalled()
    await wrapper.get('[data-testid="open-notifications"]').trigger('click')
    await flushPromises()
    await switchTab('checks')
    expect(dialog().findAll('article')).toHaveLength(1)
    expect(dialog().get('article').text()).toContain(task.name)
    await dialog().get('article [data-slot="switch"]').trigger('click')
    await flushPromises()
    expect(schedules.toggle).toHaveBeenCalledWith(task)
    await dialog().get('article button[title]').trigger('click')
    await flushPromises()
    expect(schedules.history).toHaveBeenCalledWith(task.id)
    expect(document.querySelectorAll('[role="dialog"]')).toHaveLength(2)
  })

  it('edits an existing check without changing its action, container ID or revision', async () => {
    vi.mocked(schedules.list).mockResolvedValue([task])
    vi.mocked(schedules.preview).mockResolvedValue(1800000000)
    const { wrapper } = render()
    await flushPromises()
    await wrapper.get('[data-testid="open-notifications"]').trigger('click')
    await flushPromises()
    await switchTab('checks')
    const edit = dialog().findAll('article button[title]').find(button => /^(编辑|Edit)$/.test(button.attributes('title')!))
    await edit!.trigger('click')
    await vi.waitFor(() => expect(document.querySelector('form code')).not.toBeNull())
    const form = new DOMWrapper(document.querySelector('form')!)
    expect(form.find('#task-action').exists()).toBe(false)
    await form.get('input').setValue('New name')
    await form.trigger('submit')
    await flushPromises()
    expect(schedules.save).toHaveBeenCalledExactlyOnceWith(task.id, expect.objectContaining({
      name: 'New name', action: 'check', containerId: task.containerId, revision: task.revision,
    }))
    expect(document.querySelector('form')).toBeNull()
    expect(dialog().get('article').text()).toContain(task.name)
  })

  it('keeps the alert draft after save fails and dismisses without a warning after retry', async () => {
    vi.mocked(schedules.list).mockResolvedValue([])
    vi.mocked(saveNotifySettings).mockRejectedValueOnce(new Error('offline'))
    const { wrapper } = render()
    await flushPromises()
    await wrapper.get('[data-testid="open-notifications"]').trigger('click')
    await flushPromises()
    await dialog().get('#notify-enabled').trigger('click')
    await dialog().get('[data-testid="save-alerts"]').trigger('click')
    await flushPromises()
    expect(dialog().get('#notify-enabled').attributes('aria-checked')).toBe('true')
    confirm.mockResolvedValueOnce(false)
    await dialog().get('[data-slot="dialog-close"]').trigger('click')
    await flushPromises()
    expect(confirm).toHaveBeenCalledOnce()
    await dialog().get('[data-testid="save-alerts"]').trigger('click')
    await flushPromises()
    expect(saveNotifySettings).toHaveBeenCalledTimes(2)
    expect(saveNotifySettings).toHaveBeenLastCalledWith(expect.objectContaining({ enabled: true, token: '' }))
    await dialog().get('[data-slot="dialog-close"]').trigger('click')
    await flushPromises()
    expect(confirm).toHaveBeenCalledOnce()
    expect(document.querySelector('[role="dialog"]')).toBeNull()
  })

  it('opens the legacy notification destination, preserves a draft across tabs and confirms dismissal', async () => {
    vi.mocked(schedules.list).mockResolvedValue([])
    const { router } = render()
    await router.isReady()
    await router.push('/?notify=1&keep=value')
    await flushPromises()
    expect(router.currentRoute.value.query).toEqual({ keep: 'value' })
    expect(getNotifySettings).toHaveBeenCalledOnce()
    expect(getNotifyHistory).not.toHaveBeenCalled()
    await dialog().get('#notify-enabled').trigger('click')
    await switchTab('checks')
    await switchTab('history')
    expect(getNotifyHistory).toHaveBeenCalledWith(50)
    await switchTab('alerts')
    expect(dialog().get('#notify-enabled').attributes('aria-checked')).toBe('true')
    confirm.mockResolvedValueOnce(false).mockResolvedValueOnce(true)
    await dialog().get('[data-slot="dialog-close"]').trigger('click')
    await flushPromises()
    expect(confirm).toHaveBeenCalledOnce()
    expect(document.querySelector('[role="dialog"]')).not.toBeNull()
    await dialog().get('[data-slot="dialog-close"]').trigger('click')
    await flushPromises()
    expect(document.querySelector('[role="dialog"]')).toBeNull()
    expect(saveNotifySettings).not.toHaveBeenCalled()
  })

  it('keeps checks accessible when notification settings fail to load', async () => {
    vi.mocked(getNotifySettings).mockRejectedValueOnce(new Error('offline'))
    vi.mocked(schedules.list).mockResolvedValue([task])
    const { wrapper } = render()
    await flushPromises()
    await wrapper.get('[data-testid="open-notifications"]').trigger('click')
    await flushPromises()
    expect(dialog().find('[role="alert"]').exists()).toBe(true)
    expect(dialog().find('#notify-enabled').exists()).toBe(false)
    await switchTab('checks')
    expect(dialog().get('article').text()).toContain(task.name)
  })

  it('discards a stale list after switching nodes', async () => {
    let resolve!: (data: Task[]) => void
    vi.mocked(schedules.list).mockReturnValueOnce(new Promise(r => { resolve = r }))
      .mockResolvedValueOnce([{ ...operation, name: 'Worker job' }])
    const { wrapper, nodes } = render()
    nodes.currentNodeId = 'worker'
    await flushPromises()
    resolve([operation])
    await flushPromises()
    expect(wrapper.text()).toContain('Worker job')
    expect(wrapper.text()).not.toContain(operation.name)
  })

  it('discards an old confirmation when another node has the same task ID', async () => {
    let accept!: (value: boolean) => void
    confirm.mockReturnValue(new Promise(r => { accept = r }))
    vi.mocked(schedules.list).mockResolvedValue([operation])
    const { wrapper, nodes } = render()
    await flushPromises()
    await wrapper.get('article button[data-slot="button"]').trigger('click')
    expect(confirm).toHaveBeenCalledOnce()
    nodes.currentNodeId = 'worker'
    await flushPromises()
    accept(true)
    await flushPromises()
    expect(schedules.run).not.toHaveBeenCalled()
  })

  it('creates one check from the notifications dialog without offering mutating actions', async () => {
    const { form: wrapper } = await newChecks()
    const form = wrapper.element
    expect(form.querySelector('#task-action')).toBeNull()
    await chooseTarget()
    expect(form.querySelector('[data-slot="badge"]')?.textContent).toContain('web')
    await vi.waitFor(() => expect(form.querySelector('button[type="submit"]')?.hasAttribute('disabled')).toBe(false))
    form.dispatchEvent(new Event('submit', { cancelable: true }))
    await flushPromises()
    expect(schedules.save).toHaveBeenCalledWith(undefined, expect.objectContaining({
      name: 'Daily', action: 'check', cron: '0 3 * * *', containerId: 'aaaaaaaaaaaa', enabled: true,
    }))
  })

  it('selects multiple checks across searches and removes selected targets individually', async () => {
    const { form } = await newChecks()
    await chooseTarget()
    const input = targetInput()
    await input.setValue('redis')
    await flushPromises()
    expect(targetOptions()).toHaveLength(2)
    await targetOptions()[0]!.trigger('click')
    await flushPromises()
    expect(targetOptions()[0]!.attributes('aria-selected')).toBe('true')
    await targetOptions()[1]!.trigger('click')
    await flushPromises()
    expect(form.findAll('[data-slot="badge"]')).toHaveLength(3)
    await input.trigger('keydown', { key: 'Escape' })
    await flushPromises()
    await form.get('[data-slot="badge"] button').trigger('click')
    expect(form.findAll('[data-slot="badge"]')).toHaveLength(2)
    await form.trigger('submit')
    await flushPromises()
    expect(schedules.save).toHaveBeenCalledTimes(2)
    for (const [index, containerId, name] of [[1, '012345abcdef', 'Redis'], [2, '9876543210ff', 'worker-redis']] as const) {
      expect(schedules.save).toHaveBeenNthCalledWith(index, undefined, expect.objectContaining({
        name: 'Daily · ' + name, containerId, action: 'check', cron: '0 3 * * *', enabled: true, revision: 0,
      }))
    }
    expect(document.querySelector('form')).toBeNull()
  })

  it('selects only matches and retries just the unconfirmed check after a partial failure', async () => {
    const { form } = await newChecks()
    vi.mocked(schedules.save).mockResolvedValueOnce(undefined).mockRejectedValueOnce(new Error('missing'))
    await targetInput().setValue('REDIS')
    await flushPromises()
    await targetInput().trigger('keydown', { key: 'Escape' })
    await flushPromises()
    const all = form.get('button[type="button"]')
    expect(all.text()).toMatch(/全选匹配项|Select matches/)
    await all.trigger('click')
    await all.trigger('click')
    expect(form.findAll('[data-slot="badge"]')).toHaveLength(2)
    await form.trigger('submit')
    await flushPromises()
    expect(form.get('[role="alert"]').text()).toContain('1')
    expect(targetInput().element.value).toBe('')
    expect(form.findAll('[data-slot="badge"]').map(badge => badge.text())).toEqual(['worker-redis'])
    await form.trigger('submit')
    await flushPromises()
    expect(vi.mocked(schedules.save).mock.calls.map(([, input]) => input.name))
      .toEqual(['Daily · Redis', 'Daily · worker-redis', 'Daily · worker-redis'])
  })

  it('clears every selected check without creating a task', async () => {
    const { form } = await newChecks()
    await form.get('button[type="button"]').trigger('click')
    expect(form.findAll('[data-slot="badge"]')).toHaveLength(3)
    const clear = form.findAll('button').find(button => /^(清空|Clear)$/.test(button.text()))!
    await clear.trigger('click')
    expect(form.find('[data-slot="badge"]').exists()).toBe(false)
    expect(form.get('button[type="submit"]').attributes('disabled')).toBeDefined()
    expect(schedules.save).not.toHaveBeenCalled()
  })

  it('offers only explicit single-container operations on the main page', async () => {
    vi.mocked(schedules.list).mockResolvedValue([])
    vi.mocked(schedules.preview).mockResolvedValue(1800000000)
    const { wrapper } = render()
    await flushPromises()
    await wrapper.get('[data-testid="new-operation"]').trigger('click')
    await flushPromises()
    const form = new DOMWrapper(document.querySelector('form')!)
    await form.get('input').setValue('Restart')
    await chooseTarget()
    await vi.waitFor(() => expect(form.find('code').exists()).toBe(true))
    expect(form.get('button[type="submit"]').attributes('disabled')).toBeDefined()
    await form.trigger('submit')
    expect(schedules.save).not.toHaveBeenCalled()
    await form.get('#task-action').trigger('keydown', { key: 'Enter' })
    await flushPromises()
    const options = document.querySelectorAll('[data-slot="select-content"] [role="option"]')
    expect(options).toHaveLength(3)
    expect(Array.from(options).map(el => el.textContent).join()).not.toMatch(/状态检查|Check status/)
    await new DOMWrapper(options[1]!).trigger('keydown', { key: 'Enter' })
    await flushPromises()
    await form.trigger('submit')
    await flushPromises()
    expect(schedules.save).toHaveBeenCalledExactlyOnceWith(undefined, expect.objectContaining({ action: 'restart', containerId: 'aaaaaaaaaaaa' }))
  })

  it('stops the batch when the selected node changes during creation', async () => {
    const { nodes, form } = await newChecks()
    let finish!: () => void
    vi.mocked(schedules.save).mockReturnValueOnce(new Promise<void>(resolve => { finish = resolve }))
    await form.get('button[type="button"]').trigger('click')
    await form.trigger('submit')
    await form.trigger('submit')
    nodes.currentNodeId = 'worker'
    await flushPromises()
    finish()
    await flushPromises()
    expect(schedules.save).toHaveBeenCalledOnce()
    expect(document.querySelector('form')).toBeNull()
  })

  it('requires a replacement before saving a task whose container is missing', async () => {
    vi.mocked(schedules.preview).mockResolvedValue(1800000000)
    const missing = { ...task, containerId: 'b'.repeat(64), containerName: 'old-web' }
    mount(TaskEditor, { props: { task: missing, saving: false }, attachTo: document.body })
    await vi.waitFor(() => expect(document.querySelector('form code')).not.toBeNull())
    const save = document.querySelector<HTMLButtonElement>('form button[type="submit"]')!
    expect(targetInput().element.value).toContain('old-web')
    expect(save.disabled).toBe(true)
    await chooseTarget()
    expect(save.disabled).toBe(false)
  })

  it('filters by name or ID and never saves a query or the previous selection', async () => {
    vi.mocked(schedules.preview).mockResolvedValue(1800000000)
    const editor = mount(TaskEditor, { props: { task, saving: false }, attachTo: document.body })
    await vi.waitFor(() => expect(document.querySelector('form code')).not.toBeNull())
    const input = targetInput()
    const form = new DOMWrapper(document.querySelector('form')!)
    const save = form.get('button[type="submit"]')
    expect(input.element.value).toContain('web')
    await input.setValue('REDIS')
    await flushPromises()
    expect(targetOptions().map(item => item.attributes('title'))).toEqual(['Redis', 'worker-redis'])
    await input.trigger('keydown', { key: 'Escape' })
    await flushPromises()
    await input.trigger('click')
    await flushPromises()
    expect(targetOptions()).toHaveLength(2)
    expect(save.attributes('disabled')).toBeDefined()
    await input.setValue('unknown')
    await flushPromises()
    expect(targetOptions()).toHaveLength(0)
    expect(document.querySelector('[role="listbox"]')?.textContent).toMatch(/没有匹配的容器|No matching containers/)
    await form.trigger('submit')
    expect(editor.emitted('save')).toBeUndefined()
    await input.setValue('')
    await flushPromises()
    expect(targetOptions()).toHaveLength(3)
    await input.setValue('45ABC')
    await flushPromises()
    expect(targetOptions()).toHaveLength(1)
    await input.trigger('keydown', { key: 'Enter' })
    await flushPromises()
    expect(input.element.value).toBe('Redis · 012345abcdef')
    expect(editor.emitted('save')).toBeUndefined()
    await form.trigger('submit')
    expect(editor.emitted('save')?.[0]?.[0]).toMatchObject({ containerId: '012345abcdef' })
  })

  it('keeps numeric schedule values, including Sunday and minute zero, across dropdown changes', async () => {
    vi.mocked(schedules.preview).mockResolvedValue(1800000000)
    const editor = mount(TaskEditor, { props: { task, saving: false }, attachTo: document.body })
    await flushPromises()
    expect(document.querySelector('#task-action')).toBeNull()
    await choose('frequency', 1)
    await choose('weekday', 6)
    await vi.waitFor(() => expect(document.querySelector('form code')?.textContent).toBe('0 3 * * 0'))
    await choose('frequency', 3)
    await choose('interval', 0)
    await vi.waitFor(() => expect(document.querySelector('form code')?.textContent).toBe('*/5 * * * *'))
    await choose('frequency', 2)
    await choose('minute', 59)
    await choose('minute', 0)
    const zone = new DOMWrapper(document.querySelector<HTMLInputElement>('#task-timezone')!)
    await zone.setValue('Europe/Paris')
    await zone.trigger('blur')
    await vi.waitFor(() => expect(schedules.preview).toHaveBeenLastCalledWith({ timezone: 'Europe/Paris', cron: '0 * * * *' }))
    await flushPromises()
    document.querySelector('form')!.dispatchEvent(new Event('submit', { cancelable: true }))
    expect(editor.emitted('save')?.[0]?.[0]).toMatchObject({
      containerId: task.containerId, action: 'check', timezone: 'Europe/Paris', cron: '0 * * * *',
    })
  })
})
