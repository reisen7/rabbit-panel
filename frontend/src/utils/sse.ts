export interface SSEEvent {
  event: string
  data: string
}

/**
 * Spec-compliant SSE stream parser that preserves event/data state across arbitrary chunk boundaries
 * and flushes trailing events on EOF.
 */
export async function consumeSSEStream(
  body: ReadableStream<Uint8Array>,
  onEvent: (evt: SSEEvent, stop: () => void) => void,
  signal?: AbortSignal
): Promise<void> {
  const reader = body.getReader()
  const decoder = new TextDecoder()
  let buffer = ''
  let eventName = ''
  let dataLines: string[] = []

  // A terminal event may share a chunk with more data. Stop dispatching immediately,
  // without waiting for the sender to close the connection.
  let stopped = false
  const stop = () => {
    if (stopped) return
    stopped = true
    void reader.cancel().catch(() => {})
  }

  const dispatch = () => {
    if (dataLines.length === 0) {
      eventName = ''
      return
    }
    const evt: SSEEvent = {
      event: eventName || 'message',
      data: dataLines.join('\n'),
    }
    eventName = ''
    dataLines = []
    onEvent(evt, stop)
  }

  const processLine = (rawLine: string) => {
    const line = rawLine.endsWith('\r') ? rawLine.slice(0, -1) : rawLine
    if (line === '') {
      dispatch()
      return
    }
    if (line.startsWith(':')) {
      return
    }
    if (line.startsWith('event:')) {
      eventName = line.slice(6).trim()
    } else if (line.startsWith('data:')) {
      const value = line.slice(5)
      dataLines.push(value.startsWith(' ') ? value.slice(1) : value)
    }
  }

  try {
    signal?.throwIfAborted()
    signal?.addEventListener('abort', stop, { once: true })
    while (true) {
      const { done, value } = await reader.read()
      if (stopped) return
      if (done) break

      buffer += decoder.decode(value, { stream: true })
      const lines = buffer.split('\n')
      buffer = lines.pop() ?? ''
      for (const line of lines) {
        processLine(line)
        if (stopped) return
      }
    }

    buffer += decoder.decode()
    if (buffer.length > 0) {
      for (const line of buffer.split('\n')) {
        processLine(line)
        if (stopped) return
      }
    }
    dispatch()
  } catch (error) {
    stop()
    throw error
  } finally {
    signal?.removeEventListener('abort', stop)
    reader.releaseLock()
  }
}

export function isAbortError(error: unknown): boolean {
  return (
    (error instanceof DOMException && error.name === 'AbortError') ||
    (error instanceof Error && error.name === 'AbortError')
  )
}
