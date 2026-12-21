import request, { getErrorMessage, handleUnauthorized } from '@/utils/request'
import type { AxiosRequestConfig } from 'axios'
import { targetNodeHeaders, withTargetNode, getTargetNodeId } from '@/features/node/targetNode'
import { consumeSSEStream, isAbortError } from '@/utils/sse'
import type {
  ContainerInfo,
  ContainerConfig,
  ContainerPruneResult,
  ContainerStats,
  CreateContainerRequest,
  ContainerConfigRequest,
} from './types'
import type { FileInfo } from '@/types'

type ContainerRunEvent = { type: string; message?: string; container_id?: string; id?: string }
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

  /**
   * Perform action on a container (start, stop, restart, remove)
   * @param containerId Container ID
   * @param action Action to perform
   */
  async action(containerId: string, action: 'start' | 'stop' | 'restart' | 'remove', nodeId = getTargetNodeId()): Promise<void> {
    await request.post('/containers/action', { container_id: containerId, action }, {
      headers: { 'X-Target-Node': nodeId },
    })
  },

  async prune(): Promise<ContainerPruneResult> {
    const response = await request.post<ContainerPruneResult>('/containers/prune', {}, {
      headers: { 'X-Target-Node': getTargetNodeId() },
      suppressErrorMessage: true,
    })
    return response.data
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
   * @param onError Callback for errors
   * @param onComplete Callback when complete
   */
  async createRawStream(
    command: string,
    onMessage: (data: ContainerRunEvent) => void,
    onError: (error: string) => void,
    onComplete: () => void,
    signal?: AbortSignal
  ): Promise<void> {
    try {
      const response = await fetch('/api/containers/run/raw', {
        method: 'POST',
        headers: {
          'Content-Type': 'application/json',
          ...targetNodeHeaders(),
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
        onError(text || 'Request failed')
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
            const parsed = JSON.parse(data) as ContainerRunEvent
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
   * Get container logs as SSE stream
   * @param containerId Container ID
   * @param tail Number of lines or 'all' for all logs
   * @param follow Whether to follow new logs (default: true)
   * @returns EventSource for streaming logs
   */
  logs(containerId: string, tail: number | string = 100, follow: boolean = true): EventSource {
    return new EventSource(withTargetNode(`/api/containers/logs?id=${encodeURIComponent(containerId)}&tail=${tail}&follow=${follow}`))
  },

  async logsOnce(containerId: string, tail: number | string = 'all'): Promise<string[]> {
    const response = await fetch(withTargetNode(`/api/containers/logs?id=${encodeURIComponent(containerId)}&tail=${tail}&follow=false`), {
      headers: targetNodeHeaders(),
    })
    if (response.status === 401) handleUnauthorized()
    if (!response.ok) {
      throw new Error(await response.text() || `HTTP ${response.status}`)
    }
    const text = await response.text()
    return text
      .split('\n')
      .map((line) => line.trim())
      .filter((line) => line.startsWith('data: '))
      .map((line) => line.slice(6))
      .filter((line) => line.trim() !== '')
  },

  /**
   * Get detailed container configuration
   * @param containerId Container ID
   * @returns Container configuration details
   */
  async inspect(containerId: string): Promise<ContainerConfig> {
    const response = await request.get<ContainerConfig>('/containers/inspect', {
      params: { id: containerId },
    })
    return response.data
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

  async saveConfig(data: ContainerConfigRequest) {
    const response = await request.post<{ container_id: string; recreated: boolean; warning?: string }>(
      '/containers/config', data, { timeout: 200000 }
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
  async filesList(containerId: string, path: string): Promise<FileInfo[]> {
    const response = await request.get<FileInfo[]>('/containers/files', {
      params: { id: containerId, path },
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
  async fileMkdir(containerId: string, path: string): Promise<void> {
    await request.post('/containers/files/mkdir', { container_id: containerId, path })
  },

  /**
   * Delete file or directory in container
   * @param containerId Container ID
   * @param path Path to delete
   */
  async fileDelete(containerId: string, path: string): Promise<void> {
    await request.post('/containers/files/delete', { container_id: containerId, path })
  },

  /**
   * Upload file to container
   * @param containerId Container ID
   * @param path Target directory path
   * @param filename File name
   * @param content Base64 encoded file content
   */
  async fileUpload(containerId: string, path: string, filename: string, content: string): Promise<void> {
    await request.post('/containers/files/upload', { container_id: containerId, path, filename, content })
  },

  /**
   * Get file download URL
   * @param containerId Container ID
   * @param path File path
   * @returns Download URL
   */
  fileDownload(containerId: string, path: string): string {
    return withTargetNode(`/api/containers/files/download?id=${encodeURIComponent(containerId)}&path=${encodeURIComponent(path)}`)
  },

  /**
   * Get WebSocket URL for terminal connection
   * @param containerId Container ID
   * @returns WebSocket URL
   */
  getTerminalWsUrl(containerId: string): string {
    const protocol = window.location.protocol === 'https:' ? 'wss:' : 'ws:'
    return withTargetNode(`${protocol}//${window.location.host}/api/containers/terminal?id=${encodeURIComponent(containerId)}`)
  },
}

export default containerApi
