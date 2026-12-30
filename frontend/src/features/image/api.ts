import { isGatewayInterruption } from '@/utils/gateway'
import { isAxiosError, type AxiosProgressEvent } from 'axios'
import request, { handleUnauthorized } from '@/utils/request'
import { targetNodeHeaders, getTargetNodeId } from '@/features/node/targetNode'
import { consumeSSEStream } from '@/utils/sse'
import type { ImageDetail, ImageInfo, ImagePruneRequest, ImagePruneResult } from './types'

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

function extractErrorDetail(data: unknown): string | null {
  if (!data) return null
  if (typeof data === 'string') return data.trim() || null
  if (typeof data === 'object') {
    const record = data as Record<string, unknown>
    if (typeof record.error === 'string' && record.error.trim()) return record.error.trim()
    if (typeof record.message === 'string' && record.message.trim()) return record.message.trim()
  }
  return null
}

async function readBlobText(blob: Blob): Promise<string> {
  if (typeof blob.text === 'function') return blob.text()
  return new Promise((resolve, reject) => {
    const reader = new FileReader()
    reader.onload = () => resolve(typeof reader.result === 'string' ? reader.result : '')
    reader.onerror = () => reject(reader.error)
    reader.readAsText(blob)
  })
}

// Export uses responseType blob, so server JSON error bodies arrive as Blob objects.
async function parseBlobErrorDetail(data: unknown): Promise<string | null> {
  if (!(data instanceof Blob)) return extractErrorDetail(data)
  const text = await readBlobText(data).catch(() => '')
  if (!text.trim()) return null
  try {
    return extractErrorDetail(JSON.parse(text)) ?? text.trim()
  } catch {
    return text.trim()
  }
}

function readResponseHeader(headers: unknown, name: string): string | null {
  if (!headers || typeof headers !== 'object') return null
  const getter = (headers as { get?: (key: string) => unknown }).get
  if (typeof getter === 'function') {
    const value = getter.call(headers, name)
    if (typeof value === 'string' && value.trim()) return value
  }
  const lower = name.toLowerCase()
  for (const [key, value] of Object.entries(headers as Record<string, unknown>)) {
    if (key.toLowerCase() === lower && typeof value === 'string' && value.trim()) return value
  }
  return null
}

function decodeDispositionValue(raw: string): string {
  let value = raw.trim()
  if (value.startsWith('"') && value.endsWith('"')) {
    value = value.slice(1, -1).replace(/\\(.)/g, '$1')
  }
  return value
}

function parseContentDispositionFilename(disposition: string | null): string | null {
  if (!disposition) return null
  const extended = disposition.match(/filename\*\s*=\s*([^;]+)/i)?.[1]
  if (extended) {
    const value = decodeDispositionValue(extended)
    const parts = value.split("'")
    const encoded = parts.length >= 3 ? parts.slice(2).join("'") : value
    if (encoded.trim()) {
      try {
        return decodeURIComponent(encoded.trim()) || null
      } catch {
        return encoded.trim()
      }
    }
  }
  const basic = disposition.match(/filename\s*=\s*("(?:[^"\\]|\\.)*"|[^;]+)/i)?.[1]
  if (!basic) return null
  return decodeDispositionValue(basic) || null
}

function fallbackArchiveName(id: string, name?: string): string {
  return `${(name || id).replace(/[^A-Za-z0-9._-]+/g, '_')}.tar`
}

function normalizeImageDetail(data: ImageDetail): ImageDetail {
  const source = (data ?? {}) as Partial<ImageDetail>
  const labels = source.labels && typeof source.labels === 'object' && !Array.isArray(source.labels)
    ? source.labels
    : {}
  return {
    ...(source as ImageDetail),
    repoTags: Array.isArray(source.repoTags) ? source.repoTags : [],
    repoDigests: Array.isArray(source.repoDigests) ? source.repoDigests : [],
    entrypoint: Array.isArray(source.entrypoint) ? source.entrypoint : [],
    cmd: Array.isArray(source.cmd) ? source.cmd : [],
    exposedPorts: Array.isArray(source.exposedPorts) ? source.exposedPorts : [],
    volumes: Array.isArray(source.volumes) ? source.volumes : [],
    env: Array.isArray(source.env) ? source.env : [],
    labels,
    layers: Array.isArray(source.layers) ? source.layers : [],
  }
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

  async exportImage(id: string, name?: string): Promise<{ blob: Blob; filename: string }> {
    try {
      const response = await request.post<Blob>('/images/export', { id, name }, {
        headers: { 'X-Target-Node': getTargetNodeId() },
        responseType: 'blob',
        timeout: 10 * 60 * 1000,
        suppressErrorMessage: true,
      })
      const disposition = readResponseHeader(response.headers, 'Content-Disposition')
      const filename = parseContentDispositionFilename(disposition) || fallbackArchiveName(id, name)
      return { blob: response.data, filename }
    } catch (error) {
      if (!isAxiosError(error)) throw error
      if (error.response?.status === 401) {
        handleUnauthorized()
        throw error
      }
      const detail = await parseBlobErrorDetail(error.response?.data)
      throw detail ? new Error(detail) : error
    }
  },

  async inspect(id: string, signal?: AbortSignal): Promise<ImageDetail> {
    try {
      const response = await request.get<ImageDetail>('/images/inspect', {
        params: { id },
        headers: targetNodeHeaders(),
        signal,
        suppressErrorMessage: true,
      })
      return normalizeImageDetail(response.data)
    } catch (error) {
      if (isAxiosError(error) && error.response?.status === 401) handleUnauthorized()
      throw error
    }
  },

  async importImage(
    file: File,
    onProgress?: (event: AxiosProgressEvent) => void,
    nodeId = getTargetNodeId(),
  ): Promise<{ messages: string[] }> {
    const formData = new FormData()
    formData.append('file', file)
    try {
      const response = await request.post<{ status?: string; messages?: string[] }>('/images/import', formData, {
        onUploadProgress: onProgress,
        headers: {
          ...targetNodeHeaders(nodeId),
          // Clear default application/json header so Axios transmits real multipart FormData.
          'Content-Type': undefined,
        },
        timeout: 10 * 60 * 1000,
        suppressErrorMessage: true,
      })
      const messages = Array.isArray(response.data?.messages) ? response.data.messages : []
      return { messages }
    } catch (error) {
      if (isAxiosError(error) && error.response?.status === 401) handleUnauthorized()
      throw error
    }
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

}

export default imageApi
