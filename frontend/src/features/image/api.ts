import request from '@/utils/request'
import { handleUnauthorized } from '@/utils/request'
import { targetNodeHeaders, withTargetNode } from '@/features/node/targetNode'
import { consumeSSEStream, isAbortError } from '@/utils/sse'
import type { ImageInfo } from './types'

/**
 * Image API service
 * Handles image CRUD operations and build functionality
 */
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
    await request.post('/images/pull', { name }, { timeout: 10 * 60 * 1000, suppressErrorMessage: true })
  },

  /**
   * Build an image from Dockerfile content using SSE stream
   * @param imageName Image name
   * @param tag Image tag
   * @param dockerfile Dockerfile content
   * @param onMessage Callback for each build message
   * @param onError Callback for errors
   * @param onComplete Callback when build completes
   */
  async build(
    imageName: string,
    tag: string,
    dockerfile: string,
    onMessage: (data: { type: string; message?: string; error?: string }) => void,
    onError: (error: string) => void,
    onComplete: () => void,
    signal?: AbortSignal
  ): Promise<void> {
    try {
      const response = await fetch('/api/images/build', {
        method: 'POST',
        headers: {
          'Content-Type': 'application/json',
          ...targetNodeHeaders(),
        },
        body: JSON.stringify({
          image_name: imageName,
          tag,
          dockerfile,
        }),
        signal,
      })

      if (response.status === 401) {
        handleUnauthorized()
        return
      }
      if (!response.ok) {
        const text = await response.text()
        onError(text || 'Build request failed')
        return
      }

      if (!response.body) {
        onError('No response body')
        return
      }

      await consumeSSEStream(
        response.body,
        ({ data }) => {
          try {
            const parsed = JSON.parse(data) as { type: string; message?: string; error?: string }
            onMessage(parsed)
          } catch {
            // Ignore parse errors
          }
        },
        signal
      )

      onComplete()
    } catch (error) {
      if (isAbortError(error)) return
      onError(error instanceof Error ? error.message : 'Unknown error')
    }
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
