import { isAxiosError } from 'axios'
import request, { handleUnauthorized } from '@/utils/request'
import { getTargetNodeId, withTargetNode } from '@/features/node/targetNode'
import { isGatewayInterruption } from '@/utils/gateway'
import { consumeSSEStream } from '@/utils/sse'
import { stripDockerTimestamp } from '@/features/container/logs'
import type { ComposeProject } from './types'

export class ComposeUnauthorized extends Error {}
export class ComposeFileChanged extends Error {}
export class ComposeSaveUnconfirmed extends Error {}
export class ComposeProjectExists extends Error {}
export class ComposeExclusiveUnsupported extends Error {}

export interface ComposeActionStatus {
  task_id: string
  project: string
  action: string
  status: 'idle' | 'running' | 'success' | 'failed'
  output: string
  error?: string
  started_at?: string
  finished_at?: string
}

export interface ComposeLogStreamOptions {
  project: string
  follow: boolean
  tail?: number | 'all'
  timestamps?: boolean
  service?: string
  nodeId?: string
  signal: AbortSignal
  onOpen: () => void
  onLine: (line: string) => void
}

// Capture even the local target before Axios schedules its asynchronous interceptors.
function nodeHeaders() {
  return { 'X-Target-Node': getTargetNodeId() }
}

const weakQuotedRevisionPattern = /^W\/("[^"]+")$/i

function readHeader(headers: unknown, name: string): unknown {
  if (!headers || typeof headers !== 'object') return undefined
  const record = headers as Record<string, unknown> & { get?: (key: string) => unknown }
  let raw: unknown
  if (typeof record.get === 'function') {
    raw = record.get(name)
  } else {
    const target = name.toLowerCase()
    for (const [key, value] of Object.entries(record)) {
      if (key.toLowerCase() === target) {
        raw = value
        break
      }
    }
  }
  if (Array.isArray(raw)) {
    return raw.length === 1 ? raw[0] : undefined
  }
  return raw
}

function normalizeRevision(value: unknown): string | undefined {
  if (typeof value !== 'string') return undefined
  const trimmed = value.trim()
  if (!trimmed) return undefined
  // Strip proxy-added weak ETag prefix ("W/") so older Workers using strict ETag matching still accept saves.
  const weakMatch = weakQuotedRevisionPattern.exec(trimmed)
  return weakMatch ? weakMatch[1] : trimmed
}

/**
 * Compose API service
 * Handles Docker Compose project management operations
 */
export const composeApi = {
  /**
   * Get list of all Compose projects
   * @returns Array of compose projects
   */
  async list(): Promise<ComposeProject[]> {
    const response = await request.get<ComposeProject[]>('/compose/list', { headers: nodeHeaders() })
    return response.data
  },

  /**
   * Create a new Compose project
   * @param name Project name
   */
  async create(name: string): Promise<void> {
    await request.post('/compose/create', { name }, { headers: nodeHeaders() })
  },

  /**
   * Create a Compose project only when the name is free on the target node.
   * The explicit node id is sent verbatim so an empty string addresses the Master.
   */
  async createExclusive(input: { name: string; content: string; nodeId: string }): Promise<void> {
    try {
      const response = await request.post<{ status?: string; created?: boolean }>(
        '/compose/create-exclusive',
        { name: input.name, content: input.content },
        {
          headers: { 'X-Target-Node': input.nodeId },
          suppressErrorMessage: true,
        },
      )
      if (response.data?.status !== 'success' || response.data?.created !== true) {
        throw new ComposeSaveUnconfirmed()
      }
    } catch (error) {
      if (error instanceof ComposeSaveUnconfirmed) throw error
      if (!isAxiosError<{ code?: string; error?: string }>(error)) throw error
      const response = error.response
      if (!response || isGatewayInterruption(response.status)) throw new ComposeSaveUnconfirmed()
      if (response.status === 401) {
        handleUnauthorized()
        throw new ComposeUnauthorized()
      }
      if (response.status === 409 || response.data?.code === 'compose_project_exists') {
        throw new ComposeProjectExists(response.data?.error || 'Compose project already exists')
      }
      if (response.status === 404 || response.status === 405) throw new ComposeExclusiveUnsupported()
      if (response.status >= 500 && !response.data?.error) throw new ComposeSaveUnconfirmed()
      throw new Error(response.data?.error || error.message)
    }
  },

  /**
   * Delete a Compose project (stops containers first)
   * @param project Project name
   */
  async delete(project: string): Promise<void> {
    await request.post('/compose/delete', { project }, { headers: nodeHeaders() })
  },

  /**
   * Get docker-compose.yml file content
   * @param project Project name
   * @returns File content as string
   */
  async getFile(project: string) {
    const response = await request.get<string>('/compose/file', {
      headers: nodeHeaders(),
      params: { project },
      transformResponse: [(data) => data], // Return raw string
    })
    const contentType = String(readHeader(response.headers, 'content-type') ?? '').toLowerCase()
    if (typeof response.data !== 'string' || contentType.includes('text/html')) {
      throw new Error('Invalid Compose file response')
    }
    const revision = normalizeRevision(readHeader(response.headers, 'x-compose-revision'))
      ?? normalizeRevision(readHeader(response.headers, 'etag'))
    return { content: response.data, revision }
  },

  /**
   * Save docker-compose.yml file content
   * @param project Project name
   * @param content File content
   */
  async saveFile(project: string, content: string, base: { content: string; revision?: string }) {
    const revision = normalizeRevision(base.revision)
    const body = revision
      ? { project, content, base_revision: revision }
      : { project, content, base_content: base.content }
    try {
      const response = await request.post<{ status: string; revision?: string }>('/compose/save', body, {
        headers: { ...nodeHeaders(), ...(revision ? { 'If-Match': revision } : {}) },
        suppressErrorMessage: true,
      })
      if (response.data?.status !== 'success') throw new ComposeSaveUnconfirmed()
      return normalizeRevision(response.data?.revision)
        ?? normalizeRevision(readHeader(response.headers, 'x-compose-revision'))
        ?? normalizeRevision(readHeader(response.headers, 'etag'))
    } catch (error) {
      if (!isAxiosError<{ error?: string }>(error)) throw error
      const response = error.response
      if (!response || isGatewayInterruption(response.status)) throw new ComposeSaveUnconfirmed()
      if (response.status === 412) throw new ComposeFileChanged()
      if (response.status === 401) {
        handleUnauthorized()
        throw new ComposeUnauthorized()
      }
      if (response.status >= 500 && !response.data?.error) throw new ComposeSaveUnconfirmed()
      throw new Error(response.data?.error || error.message)
    }
  },

  /**
   * Get the project's .env file content with its revision metadata.
   */
  async getEnvFile(project: string): Promise<{ content: string; exists: boolean; revision?: string }> {
    const response = await request.get<{ content?: unknown; exists?: unknown; revision?: unknown }>('/compose/env', {
      headers: nodeHeaders(),
      params: { project },
    })
    const data = response.data
    if (!data || typeof data !== 'object' || typeof data.content !== 'string') {
      throw new Error('Invalid Compose env response')
    }
    const revision = normalizeRevision(data.revision)
      ?? normalizeRevision(readHeader(response.headers, 'x-compose-revision'))
      ?? normalizeRevision(readHeader(response.headers, 'etag'))
    return { content: data.content, exists: data.exists === true, revision }
  },

  /**
   * Save the project's .env file content with conditional revision checks.
   */
  async saveEnvFile(
    project: string,
    content: string,
    baseline?: { revision?: string; content?: string },
  ): Promise<string | undefined> {
    const revision = normalizeRevision(baseline?.revision)
    const body = revision
      ? { project, content, base_revision: revision }
      : { project, content, base_content: baseline?.content ?? '' }
    try {
      const response = await request.post<{ status: string; revision?: string }>('/compose/env', body, {
        headers: { ...nodeHeaders(), ...(revision ? { 'If-Match': revision } : {}) },
        suppressErrorMessage: true,
      })
      if (response.data?.status !== 'success') throw new ComposeSaveUnconfirmed()
      return normalizeRevision(response.data?.revision)
        ?? normalizeRevision(readHeader(response.headers, 'x-compose-revision'))
        ?? normalizeRevision(readHeader(response.headers, 'etag'))
    } catch (error) {
      if (!isAxiosError<{ error?: string }>(error)) throw error
      const response = error.response
      if (!response || isGatewayInterruption(response.status)) throw new ComposeSaveUnconfirmed()
      if (response.status === 412) throw new ComposeFileChanged()
      if (response.status === 401) {
        handleUnauthorized()
        throw new ComposeUnauthorized()
      }
      if (response.status >= 500 && !response.data?.error) throw new ComposeSaveUnconfirmed()
      throw new Error(response.data?.error || error.message)
    }
  },

  /**
   * Get the latest background Compose action status for a project.
   * The explicit target node prevents polling a different node after a switch.
   */
  async actionStatus(project: string, targetNode?: string, signal?: AbortSignal): Promise<ComposeActionStatus> {
    const response = await request.get<ComposeActionStatus>('/compose/action/status', {
      headers: { 'X-Target-Node': targetNode ?? getTargetNodeId() },
      params: { project },
      signal,
      suppressErrorMessage: true,
    })
    return response.data
  },

  /**
   * Get Compose project status with container details
   * @param project Project name
   * @returns Project status with containers
   */
  async status(project: string): Promise<ComposeProject> {
    const response = await request.get<ComposeProject>('/compose/status', {
      headers: nodeHeaders(),
      params: { project },
    })
    return response.data
  },

  async streamLogs(options: ComposeLogStreamOptions): Promise<void> {
    const { project, follow, timestamps, service, signal, onOpen, onLine } = options
    const nodeId = options.nodeId ?? getTargetNodeId()
    const tail = options.tail ?? (follow ? 100 : 'all')
    const params = new URLSearchParams({
      project,
      tail: String(tail),
      follow: String(follow),
    })
    if (timestamps !== undefined) params.set('timestamps', String(timestamps))
    if (service) params.set('service', service)
    const url = withTargetNode(`/api/compose/logs?${params.toString()}`, nodeId)
    const response = await fetch(url, {
      headers: { 'X-Target-Node': nodeId, Accept: 'text/event-stream' },
      signal,
    })
    if (response.status === 401) {
      handleUnauthorized()
      throw Object.assign(new Error('HTTP 401'), { status: 401, handled: true })
    }
    if (!response.ok || !response.body) {
      const message = (await response.text().catch(() => '')) || `HTTP ${response.status}`
      throw Object.assign(new Error(message), { status: response.status })
    }
    const needsLegacyTimestampStrip = timestamps === false && !response.headers.get('X-Log-Timestamps')
    signal.throwIfAborted()
    onOpen()
    await consumeSSEStream(response.body, ({ event, data }, stop) => {
      if (event === 'done') {
        stop()
        return
      }
      if (event === 'error') {
        throw new Error(data || 'Log stream failed')
      }
      onLine(needsLegacyTimestampStrip ? stripDockerTimestamp(data) : data)
    }, signal)
  },
}

export default composeApi
