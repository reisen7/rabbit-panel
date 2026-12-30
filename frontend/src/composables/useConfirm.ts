import { shallowRef } from 'vue'

export interface ConfirmOptions {
  title?: string
  description?: string
  confirmText?: string
  cancelText?: string
  destructive?: boolean
}

interface PendingConfirm extends ConfirmOptions {
  id: number
  resolve: (value: boolean) => void
}

const pending = shallowRef<PendingConfirm | null>(null)
const queue: PendingConfirm[] = []
let nextId = 0

function confirm(options: ConfirmOptions): Promise<boolean> {
  return new Promise((resolve) => {
    const request = { ...options, id: ++nextId, resolve }
    if (pending.value) queue.push(request)
    else pending.value = request
  })
}

// The dialog action and the underlying close event can both fire for one click.
function handleResult(value: boolean, request = pending.value) {
  if (!request || request !== pending.value) return
  pending.value = queue.shift() ?? null
  request.resolve(value)
}

export function cancelAllConfirms() {
  const active = pending.value
  const waiting = queue.splice(0)
  pending.value = null
  active?.resolve(false)
  for (const request of waiting) request.resolve(false)
}

export function useConfirm() {
  return { pending, confirm, handleResult }
}
