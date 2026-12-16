import { describe, it, expect } from 'vitest'
import { consumeSSEStream, isAbortError, type SSEEvent } from '@/utils/sse'

function streamFromChunks(chunks: string[]): ReadableStream<Uint8Array> {
  const encoder = new TextEncoder()
  return new ReadableStream<Uint8Array>({
    start(controller) {
      for (const chunk of chunks) {
        controller.enqueue(encoder.encode(chunk))
      }
      controller.close()
    },
  })
}

describe('consumeSSEStream (F4)', () => {
  it('preserves event type across arbitrary chunk boundaries', async () => {
    const received: SSEEvent[] = []
    // event: log 和 data: 分别落在不同 chunk（修复前 composeApi.actionStream 会把 eventType 清空丢事件）
    const body = streamFromChunks([
      'event: log\n',
      'data: line-1\n\n',
      'event: err',
      'or\r\ndata: boom\r\n\r\n',
      'event: done\ndata: success',
    ])

    await consumeSSEStream(body, (evt) => received.push(evt))

    expect(received).toEqual([
      { event: 'log', data: 'line-1' },
      { event: 'error', data: 'boom' },
      { event: 'done', data: 'success' },
    ])
  })

  it('supports multi-line data and default message event', async () => {
    const received: SSEEvent[] = []
    const body = streamFromChunks([
      ': heartbeat comment\n\n',
      'data: {"type":"chunk","text":"hi"}\n\n',
      'event: log\ndata: first\ndata: second\n\n',
    ])

    await consumeSSEStream(body, (evt) => received.push(evt))

    expect(received).toEqual([
      { event: 'message', data: '{"type":"chunk","text":"hi"}' },
      { event: 'log', data: 'first\nsecond' },
    ])
  })

  it('aborts cleanly when signal is already aborted', async () => {
    const controller = new AbortController()
    controller.abort()

    const body = streamFromChunks(['data: hello\n\n'])
    let caught: unknown
    try {
      await consumeSSEStream(body, () => {}, controller.signal)
    } catch (e) {
      caught = e
    }
    expect(isAbortError(caught)).toBe(true)
    expect(body.locked).toBe(false)
  })

  it('cancels the source and releases the lock when a callback throws', async () => {
    let cancelled = false
    const body = new ReadableStream<Uint8Array>({
      start(controller) { controller.enqueue(new TextEncoder().encode('data: hello\n\n')) },
      cancel() { cancelled = true },
    })
    await expect(consumeSSEStream(body, () => { throw new Error('bad event') })).rejects.toThrow('bad event')
    expect(cancelled).toBe(true)
    expect(body.locked).toBe(false)
  })
})
