import request from '@/utils/request'
import type { RegistryInfo, CreateRegistryRequest, RegistryTestResult } from './types'

/**
 * Registry API service
 * Handles Docker registry CRUD operations
 */
export const registryApi = {
  /**
   * Get list of all registries
   * @returns Array of registry info
   */
  async list(targetNodeId?: string): Promise<RegistryInfo[]> {
    // An explicit empty header opts out of the selected Worker.
    const config = targetNodeId === undefined ? undefined : { headers: { 'X-Target-Node': targetNodeId } }
    const response = await request.get<RegistryInfo[]>('/registries', config)
    return response.data
  },

  /**
   * Create a new registry
   * @param data Registry creation request
   * @returns Created registry info
   */
  async create(data: CreateRegistryRequest): Promise<RegistryInfo> {
    const response = await request.post<RegistryInfo>('/registries/create', data)
    return response.data
  },

  /**
   * Update an existing registry
   * @param id Registry ID
   * @param data Partial registry data to update
   * @returns Updated registry info
   */
  async update(id: string, data: Partial<CreateRegistryRequest>): Promise<RegistryInfo> {
    const response = await request.post<RegistryInfo>('/registries/create', {
      ...data,
      url: data.url || id,
      previous_url: id,
    })
    return response.data
  },

  /**
   * Remove a registry by ID
   * @param id Registry ID
   */
  async remove(id: string): Promise<void> {
    await request.post('/registries/remove', { url: id })
  },

  /**
   * Test registry connection
   * @param id Registry ID
   * @returns Test result with success status and message
   */
  async test(id: string, data?: Partial<CreateRegistryRequest>): Promise<RegistryTestResult> {
    const response = await request.post<RegistryTestResult>('/registries/test', {
      url: data?.url || id,
      username: data?.username || '',
      password: data?.password || '',
    })
    return response.data
  },
}

export default registryApi
