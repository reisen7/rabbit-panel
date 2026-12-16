import { afterEach, beforeEach, expect, it, vi } from 'vitest'
import { createPinia, setActivePinia } from 'pinia'
import request from '@/utils/request'
import { useNetworkStore } from '@/features/network/store'
import { useRegistryStore } from '@/features/registry/store'
import { useImageStore } from '@/features/image/store'
import { useComposeStore } from '@/features/compose/store'
import { useVolumeStore } from '@/features/volume/store'

vi.mock('@/utils/request', () => ({ default: { get: vi.fn() } }))
beforeEach(() => { setActivePinia(createPinia()) })
afterEach(() => { vi.resetAllMocks() })

const stores = [
  ['networks', useNetworkStore, 'fetchNetworks'],
  ['registries', useRegistryStore, 'fetchRegistries'],
  ['images', useImageStore, 'fetchImages'],
  ['projects', useComposeStore, 'fetchProjects'],
  ['volumes', useVolumeStore, 'fetchVolumes'],
] as const

it.each(stores)('does not let old %s reads replace the active node or end its loading state', async (key, create, method) => {
  const store = create() as unknown as {
    prepareNodeSwitch(): void; loading: boolean; error: string | null
  } & Record<typeof key, { name: string }[]> & Record<typeof method, () => Promise<void>>
  let finish!: () => void
  let reject!: () => void
  const get = vi.mocked(request.get)
  get.mockImplementationOnce(() => new Promise(resolve => { finish = () => resolve({ data: [{name:'old'}] }) }))
    .mockImplementationOnce(() => new Promise((_, fail) => { reject = () => fail(new Error('old error')) }))
    .mockResolvedValueOnce({ data: [{name:'new'}] })
  const oldest = store[method]()
  store.prepareNodeSwitch()
  const previous = store[method]()
  finish()
  await oldest
  expect(store.loading).toBe(true)
  expect(store[key]).toEqual([])
  store.prepareNodeSwitch()
  await store[method]()
  reject()
  await previous
  expect(store[key].map(item => item.name)).toEqual(['new'])
  expect(store.error).toBeNull()
  expect(store.loading).toBe(false)
})

it('ignores status from a previous visit to the same project', async () => {
  const store = useComposeStore()
  let finish!: () => void
  vi.mocked(request.get).mockImplementationOnce(() => new Promise(resolve => {
    finish = () => resolve({ data: { name: 'app', status: 'running' } })
  }))
  const pending = store.fetchProjectStatus('app')
  store.prepareNodeSwitch()
  store.projects = [{ name: 'app', status: 'stopped' }]
  finish()
  await pending
  expect(store.projects[0].status).toBe('stopped')
})
