import { isAxiosError } from 'axios'
import request, { handleUnauthorized } from '@/utils/request'
import { getTargetNodeId } from '@/features/node/targetNode'
import { isGatewayInterruption } from '@/utils/gateway'
import type { ComposeProject } from './types'

export class ComposeUnauthorized extends Error {}
export class ComposeFileChanged extends Error {}
export class ComposeSaveUnconfirmed extends Error {}

// Capture even the local target before Axios schedules its asynchronous interceptors.
function nodeHeaders() {
  return { 'X-Target-Node': getTargetNodeId() }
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
    const contentType = String(response.headers?.['content-type'] ?? '').toLowerCase()
    if (typeof response.data !== 'string' || contentType.includes('text/html')) {
      throw new Error('Invalid Compose file response')
    }
    return { content: response.data, revision: response.headers?.etag as string | undefined }
  },

  /**
   * Save docker-compose.yml file content
   * @param project Project name
   * @param content File content
   */
  async saveFile(project: string, content: string, base: { content: string; revision?: string }) {
    const { revision } = base
    const body = revision
      ? { project, content, base_revision: revision }
      : { project, content, base_content: base.content }
    try {
      const response = await request.post<{ status: string }>('/compose/save', body, {
        headers: { ...nodeHeaders(), ...(revision ? { 'If-Match': revision } : {}) },
        suppressErrorMessage: true,
      })
      if (response.data?.status !== 'success') throw new ComposeSaveUnconfirmed()
      return response.headers?.etag as string | undefined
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
}

export default composeApi
