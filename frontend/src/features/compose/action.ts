import { handleUnauthorized } from '@/utils/request'
import { targetNodeHeaders } from '@/features/node/targetNode'
import { isGatewayInterruption } from '@/utils/gateway'
import { consumeSSEStream } from '@/utils/sse'

export type ComposeAction = 'up' | 'down' | 'restart' | 'pull'
export type ActionResult = 'success' | 'failed' | 'unknown'

export async function runComposeAction(
  project: string,
  action: ComposeAction,
  signal: AbortSignal,
  append: (line: string) => void,
): Promise<ActionResult | null> {
  try {
    const response = await fetch('/api/compose/action', {
      method: 'POST',
      headers: { 'Content-Type': 'application/json', ...targetNodeHeaders() },
      body: JSON.stringify({ project, action }),
      signal,
    })
    if (signal.aborted) return null
    if (response.status === 401) {
      handleUnauthorized()
      return null
    }
    if (isGatewayInterruption(response.status)) return 'unknown'
    if (!response.ok) {
      const detail = await response.text()
      if (response.status >= 500 && (!detail.trim() || detail.trimStart().startsWith('<'))) return 'unknown'
      append(detail || 'HTTP ' + response.status)
      return 'failed'
    }
    if (!response.body) return 'unknown'

    // HTTP 200 only opens the stream. EOF before an explicit result is inconclusive.
    let result: ActionResult = 'unknown'
    await consumeSSEStream(response.body, ({ event, data }, stop) => {
      if (event === 'log') append(data)
      if (event === 'error') {
        append(data)
        result = 'failed'
        stop()
      } else if (event === 'done') {
        if (data === 'success' || data === 'failed') result = data
        stop()
      }
    }, signal)
    return result
  } catch {
    return signal.aborted ? null : 'unknown'
  }
}
