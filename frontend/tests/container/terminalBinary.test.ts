import { afterEach, expect, it, vi } from 'vitest'
import { enableAutoUnmount, flushPromises, mount } from '@vue/test-utils'
import ContainerTerminal from '@/features/container/components/ContainerTerminal.vue'

const terminalMock = vi.hoisted(() => {
  const writes: unknown[] = []
  class MockTerminal {
    cols = 80
    rows = 24
    write(data: unknown) {
      writes.push(data)
    }
    loadAddon() {}
    open() {}
    focus() {}
    dispose() {}
    clear() {}
    onData() {}
    onResize() {}
  }
  return { writes, MockTerminal }
})

vi.mock('@xterm/xterm', () => ({ Terminal: terminalMock.MockTerminal }))
vi.mock('@xterm/addon-fit', () => ({ FitAddon: class { fit() {} } }))
vi.mock('@xterm/addon-web-links', () => ({ WebLinksAddon: class {} }))

const passthrough = { template: '<div><slot /></div>' }

const sockets: FakeWebSocket[] = []

class FakeWebSocket {
  static OPEN = 1
  static CLOSED = 3
  url: string
  binaryType: BinaryType = 'blob'
  readyState = FakeWebSocket.OPEN
  onopen: ((event: Event) => void) | null = null
  onmessage: ((event: MessageEvent) => void) | null = null
  onerror: ((event: Event) => void) | null = null
  onclose: ((event: CloseEvent) => void) | null = null
  send = vi.fn()
  close = vi.fn()

  constructor(url: string) {
    this.url = url
    sockets.push(this)
  }
}

enableAutoUnmount(afterEach)
afterEach(() => {
  vi.restoreAllMocks()
  vi.unstubAllGlobals()
  sockets.length = 0
  terminalMock.writes.length = 0
})

it('requests arraybuffer frames and writes split UTF-8 bytes straight to xterm', async () => {
  vi.stubGlobal('WebSocket', FakeWebSocket)
  vi.stubGlobal('ResizeObserver', class {
    observe() {}
    unobserve() {}
    disconnect() {}
  })

  const wrapper = mount(ContainerTerminal, {
    props: { visible: true, containerId: 'abc123', containerName: 'web' },
    global: {
      stubs: {
        Dialog: passthrough,
        DialogClose: passthrough,
        DialogContent: passthrough,
        DialogDescription: passthrough,
        DialogHeader: passthrough,
        DialogTitle: passthrough,
      },
    },
  })
  await flushPromises()

  expect(sockets).toHaveLength(1)
  const socket = sockets[0]!
  expect(socket.binaryType).toBe('arraybuffer')

  const first = new Uint8Array([0xe8, 0xa1]).buffer
  const second = new Uint8Array([0x8c]).buffer
  socket.onmessage?.({ data: first } as MessageEvent)
  socket.onmessage?.({ data: second } as MessageEvent)

  expect(terminalMock.writes).toHaveLength(2)
  expect(terminalMock.writes[0]).toBeInstanceOf(Uint8Array)
  expect(terminalMock.writes[1]).toBeInstanceOf(Uint8Array)
  expect(Array.from(terminalMock.writes[0] as Uint8Array)).toEqual([0xe8, 0xa1])
  expect(Array.from(terminalMock.writes[1] as Uint8Array)).toEqual([0x8c])

  const combined = new Uint8Array([
    ...(terminalMock.writes[0] as Uint8Array),
    ...(terminalMock.writes[1] as Uint8Array),
  ])
  const decoded = new TextDecoder().decode(combined)
  expect(decoded).toBe('行')
  expect(decoded).not.toContain('\uFFFD')

  wrapper.unmount()
})
