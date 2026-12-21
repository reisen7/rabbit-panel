import { onBeforeUnmount, ref } from 'vue'
import { createWeChatQR, getWeChatQRStatus, submitWeChatVerify, type WeChatQR } from './api'

const POLL_DELAY_MS = 2000
const linkedStatuses = new Set(['confirmed', 'linked'])
const terminalStatuses = new Set([
  ...linkedStatuses, 'expired', 'error', 'failed', 'cancelled', 'blocked', 'idle',
])

export function useWeChatQR(onLinked?: () => void) {
  const qr = ref<WeChatQR | null>(null)
  const creating = ref(false)
  const code = ref('')
  let timer: ReturnType<typeof setTimeout> | undefined
  let sessionSeq = 0
  let disposed = false

  function stop() {
    sessionSeq++
    if (timer !== undefined) clearTimeout(timer)
    timer = undefined
    creating.value = false
  }

  function schedulePoll(seq: number) {
    timer = setTimeout(() => {
      timer = undefined
      void poll(seq)
    }, POLL_DELAY_MS)
  }

  function applyStatus(sample: WeChatQR, seq: number, notifyLinked = true) {
    if (seq !== sessionSeq) return
    qr.value = { ...qr.value, ...sample, image: sample.image || qr.value?.image }
    if (terminalStatuses.has(sample.status)) {
      stop()
      if (notifyLinked && linkedStatuses.has(sample.status)) onLinked?.()
    } else {
      schedulePoll(seq)
    }
  }

  async function poll(seq: number) {
    let sample: WeChatQR
    try {
      sample = (await getWeChatQRStatus()).data
    } catch {
      sample = { status: 'error' }
    }
    applyStatus(sample, seq)
  }

  async function create() {
    if (disposed) return
    stop()
    const seq = sessionSeq
    qr.value = null
    code.value = ''
    creating.value = true
    let sample: WeChatQR
    try {
      sample = (await createWeChatQR()).data
    } catch {
      // The request interceptor reports the failure.
      sample = { status: 'error' }
    }
    if (seq !== sessionSeq) return
    creating.value = false
    applyStatus(sample, seq)
  }

  function resume(initial?: WeChatQR | null) {
    if (disposed || !initial) return
    stop()
    qr.value = null
    applyStatus(initial, sessionSeq, false)
  }

  async function submit() {
    const value = code.value.trim()
    if (!value || disposed) return
    const seq = sessionSeq
    await submitWeChatVerify(value)
    if (seq === sessionSeq) code.value = ''
  }

  onBeforeUnmount(() => {
    disposed = true
    stop()
  })

  return { qr, creating, code, create, resume, submit, stop }
}
