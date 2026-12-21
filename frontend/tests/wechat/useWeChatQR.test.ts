import { afterEach, beforeEach, expect, it, vi } from 'vitest'
import { mount } from '@vue/test-utils'
import { useWeChatQR } from '@/features/wechat/useWeChatQR'
import { createWeChatQR, getWeChatQRStatus } from '@/features/wechat/api'

vi.mock('@/features/wechat/api', () => ({
  createWeChatQR: vi.fn(), getWeChatQRStatus: vi.fn(), submitWeChatVerify: vi.fn(),
}))

function render(onLinked = vi.fn()) {
  let controls!: ReturnType<typeof useWeChatQR>
  const wrapper = mount({ setup: () => { controls = useWeChatQR(onLinked); return () => null } })
  return { wrapper, controls, onLinked }
}

const pending = { data: { status: 'pending', image: 'qr-image' } } as Awaited<ReturnType<typeof createWeChatQR>>

beforeEach(() => {
  vi.useFakeTimers()
  vi.resetAllMocks()
})
afterEach(() => vi.useRealTimers())

it('discards a QR creation response arriving after unmount without starting a timer', async () => {
  let finish!: (value: typeof pending) => void
  vi.mocked(createWeChatQR).mockImplementation(() => new Promise(resolve => { finish = resolve }))
  const { wrapper, controls } = render()
  const create = controls.create()
  wrapper.unmount()
  finish(pending)
  await create
  expect(controls.qr.value).toBeNull()
  expect(vi.getTimerCount()).toBe(0)
  expect(getWeChatQRStatus).not.toHaveBeenCalled()
})

it.each(['confirmed', 'linked', 'expired', 'error', 'failed', 'cancelled', 'blocked', 'idle'])(
  'stops polling on terminal status %s', async (status) => {
    vi.mocked(createWeChatQR).mockResolvedValue(pending)
    vi.mocked(getWeChatQRStatus).mockResolvedValue({ data: { status } } as typeof pending)
    const { wrapper, controls, onLinked } = render()
    await controls.create()
    expect(vi.getTimerCount()).toBe(1)
    await vi.advanceTimersByTimeAsync(2000)
    expect(controls.qr.value?.status).toBe(status)
    expect(vi.getTimerCount()).toBe(0)
    await vi.advanceTimersByTimeAsync(10000)
    expect(getWeChatQRStatus).toHaveBeenCalledOnce()
    expect(onLinked).toHaveBeenCalledTimes(['confirmed', 'linked'].includes(status) ? 1 : 0)
    wrapper.unmount()
  },
)

it('waits for each status request and discards a late status after stop', async () => {
  let finish!: (value: typeof pending) => void
  vi.mocked(getWeChatQRStatus).mockImplementation(() => new Promise(resolve => { finish = resolve }))
  const { controls, wrapper, onLinked } = render()
  controls.resume(pending.data)
  await vi.advanceTimersByTimeAsync(10000)
  expect(getWeChatQRStatus).toHaveBeenCalledOnce()
  expect(vi.getTimerCount()).toBe(0)
  controls.stop()
  finish({ data: { status: 'linked' } } as typeof pending)
  await vi.advanceTimersByTimeAsync(10000)
  expect(onLinked).not.toHaveBeenCalled()
  expect(controls.qr.value?.status).toBe('pending')
  expect(vi.getTimerCount()).toBe(0)
  wrapper.unmount()
})
