import { useNodeList } from '@/features/node/useNodeList'
import { defineStore } from 'pinia'
import { registryApi } from './api'
import type { RegistryInfo, CreateRegistryRequest, RegistryTestResult } from './types'

/**
 * Registry store
 * Manages registry list and operations
 */
export const useRegistryStore = defineStore('registry', () => {
  // State
  const list = useNodeList<RegistryInfo>('Failed to fetch registries')
  const { items: registries, loading, error } = list

  // Actions

  /**
   * Fetch registries from API
   */
  function prepareNodeSwitch(): void {
    list.reset()
  }

  function fetchRegistries(): Promise<void> {
    return list.load(() => registryApi.list())
  }

  /**
   * Create a new registry
   * @param data Registry creation request
   */
  async function createRegistry(data: CreateRegistryRequest): Promise<void> {
    await registryApi.create(data)
    await fetchRegistries()
  }

  /**
   * Update an existing registry
   * @param id Registry ID
   * @param data Partial registry data to update
   */
  async function updateRegistry(id: string, data: Partial<CreateRegistryRequest>): Promise<void> {
    await registryApi.update(id, data)
    await fetchRegistries()
  }

  /**
   * Remove a registry by ID
   * @param id Registry ID
   */
  async function removeRegistry(id: string): Promise<void> {
    await registryApi.remove(id)
    await fetchRegistries()
  }

  /**
   * Test registry connection
   * @param id Registry ID
   * @returns Test result
   */
  async function testRegistry(id: string, data?: Partial<CreateRegistryRequest>): Promise<RegistryTestResult> {
    return await registryApi.test(id, data)
  }

  return {
    // State
    registries,
    loading,
    error,
    // Actions
    prepareNodeSwitch,
    fetchRegistries,
    createRegistry,
    updateRegistry,
    removeRegistry,
    testRegistry,
  }
})
