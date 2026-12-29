import { afterEach, expect, it, vi } from 'vitest'
import { DOMWrapper, enableAutoUnmount, flushPromises, mount } from '@vue/test-utils'
import { defineComponent, h, nextTick } from 'vue'
import SshDialog from '@/features/node/components/SshDialog.vue'
import { sshApi, type SshCredential, type SshKnownHost } from '@/features/node/sshApi'
import type { NodeInfo } from '@/features/node/types'

const xtermMock = vi.hoisted(() => ({ instances: [] as Array<{ writes: unknown[] }> }))
vi.mock('@xterm/xterm', () => {
  class Terminal {
    cols = 80
    rows = 24
    writes: unknown[] = []
    constructor() {
      xtermMock.instances.push(this)
    }
    loadAddon() {}
    open() {}
    onData() {}
    onResize() {}
    dispose() {}
    write(data: unknown) { this.writes.push(data) }
    clear() {}
    focus() {}
  }
  return { Terminal }
})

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

const SshFileExplorerStub = defineComponent({
  name: 'SshFileExplorer',
  props: { conn: { type: Object, required: true }, active: Boolean },
  setup() {
    return () => h('div', { 'data-testid': 'sftp-explorer' })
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
      SshFileExplorer: SshFileExplorerStub,
    } },
    attachTo: document.body,
  })
}

class FakeWebSocket {
  static OPEN = 1
  binaryType = 'blob'
  readyState = 1
  onopen: (() => void) | null = null
  onmessage: ((event: { data: unknown }) => void) | null = null
  onerror: (() => void) | null = null
  onclose: ((event: { code: number; reason: string; wasClean: boolean }) => void) | null = null
  sent: string[] = []
  close = vi.fn()
  constructor(public url: string) {
    sockets.push(this)
  }
  send(data: string) {
    this.sent.push(data)
  }
}

const sockets: FakeWebSocket[] = []

function installBrowserStubs() {
  sockets.length = 0
  vi.stubGlobal('WebSocket', FakeWebSocket)
  vi.stubGlobal('ResizeObserver', class {
    observe() {}
    unobserve() {}
    disconnect() {}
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

it('pins terminal payload, title and SFTP props to the frozen session during credential save', async () => {
  vi.spyOn(sshApi, 'listCredentials').mockResolvedValue([])
  let finishSave!: (record: SshCredential) => void
  const save = vi.spyOn(sshApi, 'saveCredential')
    .mockImplementation(() => new Promise(resolve => { finishSave = resolve }))
  installBrowserStubs()
  xtermMock.instances.length = 0
  const dialog = render()
  await flushPromises()
  await content().get('#ssh-host').setValue('host-a.example.test')
  await content().get('#ssh-username').setValue('alice')
  await content().get('#ssh-password').setValue('secret-a')
  await content().get('#ssh-save').trigger('click')
  const footerButtons = content().get('[data-slot="dialog-footer"]').findAll('button')
  await footerButtons[footerButtons.length - 1]!.trigger('click')
  expect(save).toHaveBeenCalledOnce()
  expect(save).toHaveBeenCalledWith(expect.objectContaining({
    host: 'host-a.example.test', username: 'alice',
  }))

  const hostInput = content().get('#ssh-host')
  expect(hostInput.attributes('disabled')).toBeDefined()
  ;(hostInput.element as HTMLInputElement).value = 'host-b.example.test'
  await hostInput.trigger('input')
  finishSave(credential(9, 'first'))
  await flushPromises()
  await nextTick()

  expect(content().text()).toContain('alice@host-a.example.test:22')
  expect(content().text()).not.toContain('host-b.example.test')
  expect(sockets).toHaveLength(1)
  const socket = sockets[0]!
  expect(socket.binaryType).toBe('arraybuffer')
  socket.onopen?.()
  expect(socket.sent).toHaveLength(1)
  expect(JSON.parse(socket.sent[0]!)).toMatchObject({
    type: 'connect', host: 'host-a.example.test', port: 22, username: 'alice', password: 'secret-a',
  })
  const explorer = dialog.findComponent(SshFileExplorerStub)
  expect(explorer.props('conn')).toEqual({
    host: 'host-a.example.test', port: 22, username: 'alice', password: 'secret-a',
  })
})

it('writes split UTF-8 ArrayBuffer frames directly to the terminal without per-frame decoding', async () => {
  vi.spyOn(sshApi, 'listCredentials').mockResolvedValue([])
  installBrowserStubs()
  xtermMock.instances.length = 0
  render()
  await flushPromises()
  await content().get('#ssh-host').setValue('host-a.example.test')
  await content().get('#ssh-username').setValue('root')
  const footerButtons = content().get('[data-slot="dialog-footer"]').findAll('button')
  await footerButtons[footerButtons.length - 1]!.trigger('click')
  await flushPromises()
  await nextTick()

  expect(sockets).toHaveLength(1)
  const socket = sockets[0]!
  expect(socket.binaryType).toBe('arraybuffer')
  const terminal = xtermMock.instances.at(-1)!
  const bytes = new TextEncoder().encode('中')
  expect(bytes).toHaveLength(3)

  socket.onmessage?.({ data: bytes.slice(0, 1).buffer })
  socket.onmessage?.({ data: bytes.slice(1).buffer })

  expect(terminal.writes).toHaveLength(2)
  expect(terminal.writes[0]).toBeInstanceOf(Uint8Array)
  expect(terminal.writes[1]).toBeInstanceOf(Uint8Array)
  const first = terminal.writes[0] as Uint8Array
  const second = terminal.writes[1] as Uint8Array
  const combined = new Uint8Array([...first, ...second])
  expect(new TextDecoder().decode(combined)).toBe('中')
})
