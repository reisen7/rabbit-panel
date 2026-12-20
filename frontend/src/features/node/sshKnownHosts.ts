import { getErrorMessage } from '@/utils/request'

export const SSH_HOST_KEY_MISMATCH_CLOSE_CODE = 4409

export interface SshHostKeyMismatch {
  host: string
  port: number
  got?: string
  message: string
}

export function parseHostKeyMismatchCloseReason(reason: string): SshHostKeyMismatch | null {
  try {
    const payload = JSON.parse(reason) as { h?: unknown; p?: unknown; g?: unknown }
    if (typeof payload.h !== 'string' || !payload.h || typeof payload.p !== 'number' || !Number.isInteger(payload.p)) return null
    return { host: payload.h, port: payload.p, got: typeof payload.g === 'string' ? payload.g : undefined, message: '' }
  } catch {
    return null
  }
}

export async function getSftpHostKeyMismatch(error: unknown): Promise<SshHostKeyMismatch | null> {
  const response = (error as { response?: { data?: unknown } } | undefined)?.response
  let data = response?.data
  // The download endpoint uses responseType: 'blob', including JSON errors.
  if (data instanceof Blob) {
    try {
      data = JSON.parse(await data.text())
    } catch {
      return null
    }
  }
  if (!data || typeof data !== 'object') return null
  const payload = data as { code?: unknown; host?: unknown; port?: unknown; got?: unknown; error?: unknown }
  if (payload.code !== 'SSH_HOST_KEY_MISMATCH' || typeof payload.host !== 'string' || typeof payload.port !== 'number') return null
  const message = getErrorMessage(data) ?? 'SSH host key mismatch'
  return {
    host: payload.host,
    port: payload.port,
    got: typeof payload.got === 'string' ? payload.got : undefined,
    message,
  }
}
