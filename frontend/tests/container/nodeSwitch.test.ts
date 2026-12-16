import { describe, it, expect, vi, afterEach } from 'vitest'
import { createPinia, setActivePinia } from 'pinia'
import { useContainerStore } from '@/features/container/store'
import { containerApi } from '@/features/container/api'
import type { ContainerInfo } from '@/features/container/types'

afterEach(() => vi.restoreAllMocks())

describe('container counts on node switch', () => {
  it.each(['success', 'failure'])('ignores a previous node’s late %s', async outcome => {
    setActivePinia(createPinia())
    const store = useContainerStore()
    let finish!: () => void
    vi.spyOn(containerApi, 'list')
      .mockImplementationOnce(() => new Promise((resolve, reject) => {
        finish = () => outcome === 'success' ? resolve([]) : reject(new Error('old node offline'))
      }))
      .mockResolvedValueOnce([{ id: 'current' } as ContainerInfo])
    const previous = store.fetchContainers()
    store.prepareNodeSwitch()
    await store.fetchContainers()
    finish()
    await previous
    expect(store.containers.map(item => item.id)).toEqual(['current'])
    expect(store.error).toBeNull()
  })
})
