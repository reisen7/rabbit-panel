import request, { handleUnauthorized } from '@/utils/request'
import { targetNodeHeaders, withTargetNode } from '@/features/node/targetNode'
import { consumeSSEStream } from '@/utils/sse'
import type { ImageInfo } from './types'

export interface BuildMessage {
  type: string
  message: string
}

interface BuildRequest {
  imageName: string
  tag: string
  dockerfile: string
}

export const imageApi = {
  /**
   * Get list of all images
   * @param refresh Force refresh from Docker daemon
   * @returns Array of image info
   */
  async list(refresh?: boolean): Promise<ImageInfo[]> {
    const response = await request.get<ImageInfo[]>('/images', {
      params: refresh ? { refresh: 'true' } : undefined,
    })
    return response.data
  },

  /**
   * Remove an image
   * @param id Image ID
   */
  async remove(id: string): Promise<void> {
    await request.post('/images/remove', { id })
  },

  /**
   * Pull an image onto the currently selected node.
   * 拉取可能持续数分钟，使用 10 分钟超时覆盖默认 30s。
   * @param name Full image reference, e.g. docker.1ms.run/library/php:latest
   */
  async pull(name: string): Promise<void> {
    const { data } = await request.post<{ status: string }>('/images/pull', { name }, {
      timeout: 10 * 60 * 1000,
      suppressErrorMessage: true,
    })
    if (data?.status !== 'success') throw new Error('Missing image pull confirmation')
  },

  // An HTTP 200 opens the stream; only an explicit success event confirms the build.
  async build(
    input: BuildRequest,
    onMessage: (message: BuildMessage) => void,
    signal: AbortSignal
  ): Promise<void> {
    const response = await fetch('/api/images/build', {
      method: 'POST',
      headers: { 'Content-Type': 'application/json', ...targetNodeHeaders() },
      body: JSON.stringify({ image_name: input.imageName, tag: input.tag, dockerfile: input.dockerfile }),
      signal,
    })
    if (response.status === 401) handleUnauthorized()
    if (!response.ok) throw new Error(await response.text() || response.statusText)
    if (!response.body) throw new Error('Missing build response')

    let succeeded = false
    await consumeSSEStream(response.body, ({ data }) => {
      const event = JSON.parse(data) as Partial<BuildMessage> & { error?: string }
      if (event.type === 'error' || event.error) {
        throw new Error(event.error || event.message || 'Docker build failed')
      }
      if (event.type === 'success') succeeded = true
      if (event.message) onMessage({ type: event.type || 'log', message: event.message })
    }, signal)
    signal.throwIfAborted()
    if (!succeeded) throw new Error('Build stream ended without a result')
  },

  /**
   * Build an image using EventSource (alternative SSE method)
   * @param imageName Image name
   * @param tag Image tag
   * @param dockerfile Dockerfile content
   * @returns EventSource for streaming build logs
   */
  buildEventSource(imageName: string, tag: string, dockerfile: string): EventSource {
    const params = new URLSearchParams({
      image_name: imageName,
      tag,
      dockerfile,
    })
    return new EventSource(withTargetNode(`/api/images/build?${params.toString()}`))
  },
}

export default imageApi
