import request from '@/utils/request'
import type { ComposeProject } from './types'
import { handleUnauthorized } from '@/utils/request'
import { targetNodeHeaders } from '@/features/node/targetNode'
import { consumeSSEStream, isAbortError } from '@/utils/sse'

/**
 * Compose action SSE callback
 */
export interface ComposeActionCallbacks {
  onLog?: (message: string) => void
  onError?: (message: string) => void
  onDone?: (success: boolean) => void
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
    const response = await request.get<ComposeProject[]>('/compose/list')
    return response.data
  },

  /**
   * Create a new Compose project
   * @param name Project name
   */
  async create(name: string): Promise<void> {
    await request.post('/compose/create', { name })
  },

  /**
   * Delete a Compose project (stops containers first)
   * @param project Project name
   */
  async delete(project: string): Promise<void> {
    await request.post('/compose/delete', { project })
  },

  /**
   * Get docker-compose.yml file content
   * @param project Project name
   * @returns File content as string
   */
  async getFile(project: string): Promise<string> {
    const response = await request.get<string>('/compose/file', {
      params: { project },
      transformResponse: [(data) => data], // Return raw string
    })
    return response.data as unknown as string
  },

  /**
   * Save docker-compose.yml file content
   * @param project Project name
   * @param content File content
   */
  async saveFile(project: string, content: string): Promise<void> {
    const { data } = await request.post<{ status: string }>('/compose/save', { project, content })
    if (data?.status !== 'success') throw new Error('Missing Compose save confirmation')
  },

  /**
   * Get Compose project status with container details
   * @param project Project name
   * @returns Project status with containers
   */
  async status(project: string): Promise<ComposeProject> {
    const response = await request.get<ComposeProject>('/compose/status', {
      params: { project },
    })
    return response.data
  },

  /**
   * Execute Compose action with SSE streaming (up, down, restart, pull, logs)
   * @param project Project name
   * @param action Action to perform
   * @param callbacks SSE event callbacks
   * @returns AbortController to cancel the request
   */
  actionStream(
    project: string,
    action: 'up' | 'down' | 'restart' | 'pull' | 'logs',
    callbacks: ComposeActionCallbacks
  ): AbortController {
    const controller = new AbortController()

    fetch(`/api/compose/action`, {
      method: 'POST',
      headers: {
        'Content-Type': 'application/json',
        ...targetNodeHeaders(),
      },
      body: JSON.stringify({ project, action }),
      signal: controller.signal
    }).then(async response => {
      if (response.status === 401) {
        handleUnauthorized()
        return
      }
      if (!response.ok) {
        const text = await response.text()
        callbacks.onError?.(text || `HTTP ${response.status}`)
        callbacks.onDone?.(false)
        return
      }

      if (!response.body) {
        callbacks.onError?.('无法读取响应流')
        callbacks.onDone?.(false)
        return
      }

      await consumeSSEStream(
        response.body,
        ({ event, data }) => {
          if (event === 'log') {
            callbacks.onLog?.(data)
          } else if (event === 'error') {
            callbacks.onError?.(data)
          } else if (event === 'done') {
            callbacks.onDone?.(data === 'success')
          }
        },
        controller.signal
      )
    }).catch(err => {
      if (!isAbortError(err)) {
        callbacks.onError?.(err instanceof Error ? err.message : '请求失败')
        callbacks.onDone?.(false)
      }
    })

    return controller
  },
}

export default composeApi
