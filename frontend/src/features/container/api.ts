import request, { getErrorMessage, handleUnauthorized } from '@/utils/request'
import { isAxiosError, type AxiosRequestConfig } from 'axios'
import { targetNodeHeaders, withTargetNode, getTargetNodeId } from '@/features/node/targetNode'
import { consumeSSEStream, isAbortError } from '@/utils/sse'
import { isFileExistsConflict } from '@/shared/fileUpload'
import { stripDockerTimestamp } from './logs'
import type {
  ContainerInfo,
  ContainerOverview,
  ContainerConfig,
  ContainerPruneResult,
  ContainerProcesses,
  ContainerStats,
  CreateContainerRequest,
  ContainerConfigRequest,
  ContainerUpdatesResponse,
  ContainerUpgradeResult,
  PortMapResponse,
} from './types'
import { isUnauthorizedError } from './updates'
import type { FileInfo } from '@/types'

type ContainerRunEvent = { type: string; message?: string; container_id?: string; id?: string }

export interface ContainerLogStreamOptions {
  follow: boolean
  tail?: number | 'all'
  timestamps?: boolean
  nodeId?: string
  signal: AbortSignal
  onOpen: () => void
  onLine: (line: string) => void
}
type ContainerFileReadResult = { content: string; truncated?: boolean; binary?: boolean; max_bytes?: number }

/**
 * Container API service
 * Handles container CRUD operations, logs, terminal, and file management
 * 
 * 字段命名规范：
 * - 所有容器 ID 字段统一使用 container_id
 * - 请求体顶层使用 snake_case；配置 changes 的字段名与后端 JSON 标签一致
 */
export const containerApi = {
  /**
   * Get list of all containers
   * @returns Array of container info
   */
  async list(refresh?: boolean, nodeId = getTargetNodeId()): Promise<ContainerInfo[]> {
    // 添加时间戳避免浏览器缓存
    const response = await request.get<ContainerInfo[]>('/containers', {
      headers: { 'X-Target-Node': nodeId },
      params: { _t: Date.now(), ...(refresh ? { refresh: 'true' } : {}) }
    })
    return response.data
  },

  async listOverview(): Promise<ContainerOverview> {
    const response = await request.get<ContainerOverview>('/containers/all', {
      params: { with_meta: 1, _t: Date.now() },
    })
    return response.data
  },

  /**
   * Perform action on a container (start, stop, restart, remove)
   * @param containerId Container ID
   * @param action Action to perform
   */
  async action(
    containerId: string,
    action: 'start' | 'stop' | 'restart' | 'remove',
    nodeId = getTargetNodeId(),
    options?: {
      source?: 'single' | 'batch'
      suppressErrorMessage?: boolean
      signal?: AbortSignal
    },
  ): Promise<void> {
    const payload: Record<string, string> = { container_id: containerId, action }
    if (options?.source === 'batch') payload.source = 'batch'
    const config: AxiosRequestConfig = {
      headers: { 'X-Target-Node': nodeId },
    }
    if (options?.suppressErrorMessage) config.suppressErrorMessage = true
    if (options?.signal) config.signal = options.signal
    await request.post('/containers/action', payload, config)
  },

  async prune(): Promise<ContainerPruneResult> {
    const response = await request.post<ContainerPruneResult>('/containers/prune', {}, {
      headers: { 'X-Target-Node': getTargetNodeId() },
      suppressErrorMessage: true,
    })
    return response.data
  },

  async checkUpdates(options: {
    id?: string
    refresh?: boolean
    nodeId?: string
    signal?: AbortSignal
  } = {}): Promise<ContainerUpdatesResponse> {
    const nodeId = options.nodeId ?? getTargetNodeId()
    const params: Record<string, string | number> = { _t: Date.now() }
    if (options.id) params.id = options.id
    if (options.refresh) params.refresh = 'true'
    const config: AxiosRequestConfig = {
      headers: { 'X-Target-Node': nodeId },
      params,
      timeout: 60000,
      suppressErrorMessage: true,
    }
    if (options.signal) config.signal = options.signal
    try {
      const response = await request.get<ContainerUpdatesResponse>('/containers/updates', config)
      const data = response.data
      return {
        ...data,
        items: Array.isArray(data?.items) ? data.items : [],
        summary: data?.summary ?? { updateAvailable: 0, upToDate: 0, skipped: 0, failed: 0 },
        checkedAt: data?.checkedAt ?? '',
      }
    } catch (error) {
      if (isUnauthorizedError(error)) handleUnauthorized()
      throw error
    }
  },

  async ports(nodeId = getTargetNodeId(), signal?: AbortSignal): Promise<PortMapResponse> {
    const config: AxiosRequestConfig = {
      headers: targetNodeHeaders(nodeId),
      suppressErrorMessage: true,
    }
    if (signal) config.signal = signal
    try {
      const response = await request.get<PortMapResponse>('/containers/ports', config)
      const data = response.data
      return {
        ...data,
        ports: Array.isArray(data?.ports) ? data.ports : [],
      }
    } catch (error) {
      if (isUnauthorizedError(error)) handleUnauthorized()
      throw error
    }
  },

  async allPorts(signal?: AbortSignal): Promise<PortMapResponse> {
    const config: AxiosRequestConfig = {
      suppressErrorMessage: true,
    }
    if (signal) config.signal = signal
    try {
      const response = await request.get<PortMapResponse>('/containers/all/ports', config)
      const data = response.data
      return {
        ...data,
        ports: Array.isArray(data?.ports) ? data.ports : [],
        nodes: Array.isArray(data?.nodes) ? data.nodes : [],
      }
    } catch (error) {
      if (isUnauthorizedError(error)) handleUnauthorized()
      throw error
    }
  },

  async upgrade(
    containerId: string,
    nodeId = getTargetNodeId(),
    signal?: AbortSignal,
  ): Promise<ContainerUpgradeResult> {
    const config: AxiosRequestConfig = {
      headers: { 'X-Target-Node': nodeId },
      timeout: 360000,
      suppressErrorMessage: true,
    }
    if (signal) config.signal = signal
    try {
      const response = await request.post<ContainerUpgradeResult>(
        '/containers/upgrade',
        { container_id: containerId },
        config,
      )
      return response.data
    } catch (error) {
      if (isUnauthorizedError(error)) handleUnauthorized()
      throw error
    }
  },

  /**
   * Create and start a new container
   * @param data Container configuration
   * @returns Created container ID
   */
  async create(data: CreateContainerRequest): Promise<{ container_id: string }> {
    const response = await request.post<{ container_id?: string; id: string }>('/containers/run', data)
    return { container_id: response.data.container_id || response.data.id }
  },

  async createStream(
    data: CreateContainerRequest,
    onMessage: (entry: { type: string; message: string }) => void,
    signal: AbortSignal,
    nodeId: string,
  ): Promise<{ container_id?: string }> {
    const response = await fetch('/api/containers/run/stream', {
      method: 'POST',
      headers: {
        'Content-Type': 'application/json',
        'X-Target-Node': nodeId,
      },
      body: JSON.stringify(data),
      signal,
    })

    if (response.status === 401) {
      handleUnauthorized()
      const err = new Error('HTTP 401') as Error & { handled?: boolean }
      err.handled = true
      throw err
    }
    if (!response.ok || !response.body) {
      const body = await response.text()
      let details: unknown = body
      try {
        details = JSON.parse(body)
      } catch {
        // Some proxies return plain text instead of the API error envelope.
      }
      throw new Error(getErrorMessage(details) || `HTTP ${response.status}`)
    }

    let containerId = ''
    await consumeSSEStream(
      response.body,
      ({ data }) => {
        try {
          const payload = JSON.parse(data) as Partial<ContainerRunEvent>
          const type = payload.type || 'log'
          const id = payload.container_id || payload.id
          if (type === 'success' && id) {
            containerId = id
          }
          onMessage({
            type,
            message: payload.message || id || '',
          })
        } catch {
          // ignore malformed event
        }
      },
      signal
    )

    return containerId ? { container_id: containerId } : {}
  },

  /**
   * Create container with streaming output using fetch
   * @param command Docker run command string
   * @param onMessage Callback for each message
   * @param nodeId Target selected when the dialog opened
   */
  async createRawStream(
    command: string,
    onMessage: (data: ContainerRunEvent) => void,
    signal: AbortSignal,
    nodeId: string,
  ): Promise<void> {
    try {
      const response = await fetch('/api/containers/run/raw', {
        method: 'POST',
        headers: {
          'Content-Type': 'application/json',
          ...targetNodeHeaders(nodeId),
        },
        body: JSON.stringify({ command }),
        signal,
      })

      if (response.status === 401) {
        handleUnauthorized()
        return
      }
      if (!response.ok) {
        const text = await response.text()
        onMessage({ type: 'error', message: text || 'Request failed' })
        return
      }

      if (!response.body) {
        onMessage({ type: 'error', message: 'No response body' })
        return
      }

      await consumeSSEStream(
        response.body,
        ({ data }) => {
          try {
            const parsed = JSON.parse(data) as ContainerRunEvent
            onMessage(parsed)
          } catch {
            // Ignore parse errors
          }
        },
        signal
      )
    } catch (error) {
      if (isAbortError(error)) return
      onMessage({ type: 'error', message: error instanceof Error ? error.message : 'Unknown error' })
    }
  },

  async streamLogs(containerId: string, options: ContainerLogStreamOptions): Promise<void> {
    const { follow, timestamps, signal, onOpen, onLine } = options
    const nodeId = options.nodeId ?? getTargetNodeId()
    const tail = options.tail ?? (follow ? 100 : 'all')
    const params = new URLSearchParams({
      id: containerId,
      tail: String(tail),
      follow: String(follow),
    })
    if (timestamps !== undefined) params.set('timestamps', String(timestamps))
    const response = await fetch(`/api/containers/logs?${params.toString()}`, {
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
    await consumeSSEStream(response.body, ({ data }) => {
      onLine(needsLegacyTimestampStrip ? stripDockerTimestamp(data) : data)
    }, signal)
  },

  /**
   * Get detailed container configuration
   * @param containerId Container ID
   * @returns Container configuration details
   */
  async inspect(
    containerId: string,
    nodeId = getTargetNodeId(),
    options: { signal?: AbortSignal; timeout?: number; suppressErrorMessage?: boolean } = {},
  ): Promise<ContainerConfig> {
    const response = await request.get<ContainerConfig>('/containers/inspect', {
      params: { id: containerId },
      headers: { 'X-Target-Node': nodeId },
      ...options,
    })
    return response.data
  },

  async processes(
    containerId: string,
    nodeId = getTargetNodeId(),
    signal?: AbortSignal,
  ): Promise<ContainerProcesses> {
    try {
      const response = await request.get<ContainerProcesses>('/containers/processes', {
        params: { id: containerId },
        headers: { 'X-Target-Node': nodeId },
        signal,
        suppressErrorMessage: true,
      })
      return response.data
    } catch (error) {
      if (isAxiosError(error) && error.response?.status === 401) handleUnauthorized()
      throw error
    }
  },

  /**
   * Update container configuration (memory, CPU, restart policy)
   * @param containerId Container ID
   * @param config Partial configuration to update
   */
  async update(containerId: string, config: { memory?: number; cpus?: number; restart?: string }): Promise<void> {
    await request.post('/containers/update', { container_id: containerId, ...config })
  },

  /**
   * Rename a container
   * @param containerId Container ID
   * @param newName New container name
   */
  async rename(containerId: string, newName: string): Promise<void> {
    await request.post('/containers/rename', { container_id: containerId, new_name: newName })
  },

  async saveConfig(data: ContainerConfigRequest, nodeId = getTargetNodeId()) {
    const response = await request.post<{ container_id: string; recreated: boolean; warning?: string }>(
      '/containers/config', data, { timeout: 240000, headers: { 'X-Target-Node': nodeId } }
    )
    return response.data
  },

  /**
   * Get container resource statistics
   * @param containerId Container ID
   * @returns Container stats (CPU, memory, network, etc.)
   */
  async getStats(containerId: string, config: Pick<AxiosRequestConfig, 'signal' | 'headers'>): Promise<ContainerStats> {
    const response = await request.get<ContainerStats>('/containers/stats', {
      ...config,
      params: { id: containerId },
    })
    return response.data
  },

  /**
   * Execute command in container
   * @param containerId Container ID
   * @param command Command array to execute
   * @returns Execution result
   */
  async exec(containerId: string, command: string[]): Promise<{ output: string; exit_code: number }> {
    const response = await request.post<{ output: string; exit_code: number }>('/containers/exec', {
      container_id: containerId,
      command,
    })
    return response.data
  },

  // File management methods

  /**
   * List files in container directory
   * @param containerId Container ID
   * @param path Directory path
   * @returns Array of file info
   */
  async filesList(containerId: string, path: string, nodeId = getTargetNodeId()): Promise<FileInfo[]> {
    const response = await request.get<FileInfo[]>('/containers/files', {
      params: { id: containerId, path },
      headers: { 'X-Target-Node': nodeId },
    })
    return response.data
  },

  /**
   * Read file content from container
   * @param containerId Container ID
   * @param path File path
   * @returns File content
   */
  async fileRead(containerId: string, path: string, nodeId: string): Promise<ContainerFileReadResult> {
    const response = await request.get<ContainerFileReadResult>('/containers/files/read', {
      params: { id: containerId, path },
      headers: { 'X-Target-Node': nodeId },
      suppressErrorMessage: true,
    })
    return response.data
  },

  /**
   * Write content to file in container
   * @param containerId Container ID
   * @param path File path
   * @param content File content
   */
  async fileWrite(containerId: string, path: string, content: string, nodeId: string): Promise<void> {
    await request.post('/containers/files/write', { container_id: containerId, path, content }, {
      headers: { 'X-Target-Node': nodeId },
    })
  },

  /**
   * Create directory in container
   * @param containerId Container ID
   * @param path Directory path
   */
  async fileMkdir(containerId: string, path: string, nodeId = getTargetNodeId()): Promise<void> {
    await request.post('/containers/files/mkdir', { container_id: containerId, path }, {
      headers: { 'X-Target-Node': nodeId },
    })
  },

  /**
   * Delete file or directory in container
   * @param containerId Container ID
   * @param path Path to delete
   */
  async fileDelete(containerId: string, path: string, nodeId = getTargetNodeId()): Promise<void> {
    await request.post('/containers/files/delete', { container_id: containerId, path }, {
      headers: { 'X-Target-Node': nodeId },
    })
  },

  /**
   * Upload file to container
   * @param containerId Container ID
   * @param path Target directory path
   * @param filename File name
   * @param content Base64 encoded file content
   */
  async fileUpload(
    containerId: string, path: string, filename: string, content: string,
    nodeId = getTargetNodeId(), overwrite = false,
  ): Promise<void> {
    await request.post('/containers/files/upload', { container_id: containerId, path, filename, content, overwrite }, {
      headers: { 'X-Target-Node': nodeId },
      suppressErrorMessage: overwrite ? false : isFileExistsConflict,
    })
  },

  /**
   * Get file download URL
   * @param containerId Container ID
   * @param path File path
   * @returns Download URL
   */
  fileDownload(containerId: string, path: string, nodeId = getTargetNodeId()): string {
    return withTargetNode(`/api/containers/files/download?id=${encodeURIComponent(containerId)}&path=${encodeURIComponent(path)}`, nodeId)
  },

  /**
   * Get WebSocket URL for terminal connection
   * @param containerId Container ID
   * @returns WebSocket URL
   */
  getTerminalWsUrl(containerId: string, nodeId = getTargetNodeId()): string {
    const protocol = window.location.protocol === 'https:' ? 'wss:' : 'ws:'
    return withTargetNode(`${protocol}//${window.location.host}/api/containers/terminal?id=${encodeURIComponent(containerId)}`, nodeId)
  },
}

export default containerApi
