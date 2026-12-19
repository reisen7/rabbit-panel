import { isGatewayInterruption } from '@/utils/gateway'
import { isAxiosError } from 'axios'
import request, { handleUnauthorized } from '@/utils/request'
import { targetNodeHeaders, withTargetNode, getTargetNodeId } from '@/features/node/targetNode'
import { consumeSSEStream } from '@/utils/sse'
import type { ImageInfo, ImagePruneRequest, ImagePruneResult } from './types'

export interface BuildMessage {
  type: string
  message: string
}

type ImageOperationResult = 'success' | 'unknown' | 'unauthorized'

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

  async prune(scope: ImagePruneRequest): Promise<ImagePruneResult> {
    const response = await request.post<ImagePruneResult>('/images/prune', scope, {
      headers: { 'X-Target-Node': getTargetNodeId() },
      suppressErrorMessage: true,
    })
    return response.data
  },

  /**
   * Pull an image onto the currently selected node.
   * 拉取可能持续数分钟，使用 10 分钟超时覆盖默认 30s。
   * @param name Full image reference, e.g. docker.1ms.run/library/php:latest
   */
  async pull(name: string): Promise<ImageOperationResult> {
    try {
      const { data } = await request.post<{ status?: string }>('/images/pull', { name }, {
        timeout: 10 * 60 * 1000,
        suppressErrorMessage: true,
      })
      return data?.status === 'success' ? 'success' : 'unknown'
    } catch (error) {
      if (!isAxiosError<{ code?: string; error?: string }>(error)) throw error
      const { response } = error
      if (response?.status === 401) {
        handleUnauthorized()
        return 'unauthorized'
      }
      if (!response || isGatewayInterruption(response.status)) return 'unknown'
      const { status, data } = response
      if (data?.code === 'pull_unconfirmed') return 'unknown'
      // The pull endpoint returns Docker failures as JSON { error: string }, not an HTML error page.
      if (status >= 500 && (typeof data?.error !== 'string' || !data.error.trim())) return 'unknown'
      throw error
    }
  },

  // An HTTP 200 opens the stream; only an explicit success event confirms the build.
  async build(
    input: BuildRequest,
    onMessage: (message: BuildMessage) => void,
    signal: AbortSignal
  ): Promise<ImageOperationResult> {
    const response = await fetch('/api/images/build', {
      method: 'POST',
      headers: { 'Content-Type': 'application/json', ...targetNodeHeaders() },
      body: JSON.stringify({ image_name: input.imageName, tag: input.tag, dockerfile: input.dockerfile }),
      signal,
    }).catch(() => null)
    signal.throwIfAborted()
    if (!response) return 'unknown'
    if (response.status === 401) {
      handleUnauthorized()
      return 'unauthorized'
    }
    if (isGatewayInterruption(response.status)) return 'unknown'
    if (!response.ok) {
      const detail = await response.text().catch(() => null)
      signal.throwIfAborted()
      if (detail === null) return 'unknown'
      if (response.status >= 500 && (!detail.trim() || detail.trimStart().startsWith('<'))) return 'unknown'
      throw new Error(detail || response.statusText)
    }
    if (!response.body) return 'unknown'

    let succeeded = false
    let failure: string | undefined
    try {
      await consumeSSEStream(response.body, ({ data }, stop) => {
        const event = JSON.parse(data) as Partial<BuildMessage> & { error?: string }
        if (event.type === 'error' || event.error) {
          failure = event.error || event.message || 'Docker build failed'
          stop()
          return
        }
        if (event.type === 'success') {
          succeeded = true
          stop()
        }
        if (event.message) onMessage({ type: event.type || 'log', message: event.message })
      }, signal)
    } catch {
      // Broken SSE or invalid JSON is not evidence of a failed Docker build.
      signal.throwIfAborted()
      return 'unknown'
    }
    signal.throwIfAborted()
    if (failure) throw new Error(failure)
    return succeeded ? 'success' : 'unknown'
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
