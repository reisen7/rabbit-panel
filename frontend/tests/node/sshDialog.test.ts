import { afterEach, expect, it, vi } from 'vitest'
import { DOMWrapper, enableAutoUnmount, flushPromises, mount } from '@vue/test-utils'
import { defineComponent, h } from 'vue'
import SshDialog from '@/features/node/components/SshDialog.vue'
import { sshApi, type SshCredential, type SshKnownHost } from '@/features/node/sshApi'
import type { NodeInfo } from '@/features/node/types'

vi.mock('@xterm/xterm', () => ({ Terminal: vi.fn() }))

enableAutoUnmount(afterEach)
afterEach(() => {
  vi.restoreAllMocks()
  vi.unstubAllGlobals()
})

const node = (id: string): NodeInfo => ({ id, name: id, address: `${id}.example.test:3958` } as NodeInfo)
const credential = (id: number, nodeId: string): SshCredential => ({
  id, node_id: nodeId, host: `saved-${nodeId}.example.test`, port: 2222, username: 'admin', created_at: '',
})

// Use a native select to exercise the dialog's credential change handler without
// depending on portal positioning or keyboard navigation inside Reka.
const Select = defineComponent({
  props: { modelValue: String },
  emits: ['update:modelValue'],
  setup(props, { emit, slots }) {
    return () => h('select', {
      value: props.modelValue,
      onChange: (event: Event) => emit('update:modelValue', (event.target as HTMLSelectElement).value),
    }, slots.default?.())
  },
})

function render() {
  return mount(SshDialog, {
    props: { visible: true, node: node('first') },
    global: { stubs: {
      Select,
      SelectTrigger: true,
      SelectContent: { template: '<slot />' },
      SelectItem: { props: ['value'], template: '<option :value="value"><slot /></option>' },
      SshFileExplorer: true,
    } },
    attachTo: document.body,
  })
}

const content = () => new DOMWrapper(document.querySelector('[role="dialog"]')!)

it('clears the selected credential on a node switch and ignores stale list responses', async () => {
  let resolveSecond!: (records: SshCredential[]) => void
  let resolveHosts!: (records: SshKnownHost[]) => void
  let resolveCurrentHosts!: (records: SshKnownHost[]) => void
  const list = vi.spyOn(sshApi, 'listCredentials')
    .mockResolvedValueOnce([credential(1, 'first')])
    .mockImplementationOnce(() => new Promise(resolve => { resolveSecond = resolve }))
    .mockResolvedValueOnce([credential(3, 'third')])
  vi.spyOn(sshApi, 'listKnownHosts')
    .mockImplementationOnce(() => new Promise(resolve => { resolveHosts = resolve }))
    .mockImplementationOnce(() => new Promise(resolve => { resolveCurrentHosts = resolve }))
  const dialog = render()
  await flushPromises()
  await content().get('select').setValue('1')
  expect(content().get<HTMLInputElement>('#ssh-host').element.value).toBe('saved-first.example.test')
  await content().get('button[aria-expanded="false"]').trigger('click')

  await dialog.setProps({ node: node('second') })
  expect(content().get<HTMLSelectElement>('select').element.value).toBe('none')
  expect(content().get<HTMLInputElement>('#ssh-host').element.value).toBe('second.example.test')
  expect(content().findAll('option').map(item => item.attributes('value'))).toEqual(['none'])
  expect(content().get('button[aria-expanded="false"]').exists()).toBe(true)

  await dialog.setProps({ node: node('third') })
  await content().get('button[aria-expanded="false"]').trigger('click')
  resolveSecond([credential(2, 'second')])
  resolveHosts([{ host: 'stale-host.example.test', port: 22, key_type: 'ssh-ed25519', fingerprint: 'test' }])
  await flushPromises()
  expect(list.mock.calls).toEqual([['first'], ['second'], ['third']])
  expect(content().findAll('option').map(item => item.attributes('value'))).toEqual(['none', '3'])
  expect(content().find('svg.animate-spin').exists()).toBe(true)
  expect(content().text()).not.toContain('stale-host.example.test')
  resolveCurrentHosts([{ host: 'current-host.example.test', port: 22, key_type: 'ssh-ed25519', fingerprint: 'test' }])
  await flushPromises()
  expect(content().text()).toContain('current-host.example.test')
})

it('never opens a WebSocket if the user cancels while saving a credential', async () => {
  vi.spyOn(sshApi, 'listCredentials').mockResolvedValue([])
  let finishSave!: (record: SshCredential) => void
  const save = vi.spyOn(sshApi, 'saveCredential').mockImplementation(() => new Promise(resolve => { finishSave = resolve }))
  const openSocket = vi.fn()
  vi.stubGlobal('WebSocket', openSocket)
  const dialog = render()
  await flushPromises()
  await content().get('#ssh-save').trigger('click')
  const [cancel, connect] = content().get('[data-slot="dialog-footer"]').findAll('button')
  await connect!.trigger('click')
  expect(save).toHaveBeenCalledOnce()

  // Resolve immediately after clicking cancel, before the parent propagates visible=false.
  const closing = cancel!.trigger('click')
  finishSave(credential(1, 'first'))
  await closing
  expect(dialog.emitted('update:visible')).toEqual([[false]])
  await dialog.setProps({ visible: false })
  await flushPromises()
  expect(openSocket).not.toHaveBeenCalled()
})
