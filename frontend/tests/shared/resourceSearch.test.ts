import { afterEach, expect, it, vi } from 'vitest'
import { createPinia } from 'pinia'
import { enableAutoUnmount, flushPromises, mount } from '@vue/test-utils'
import type { Component } from 'vue'
import Containers from '@/features/container/Containers.vue'
import Images from '@/features/image/Images.vue'
import Networks from '@/features/network/Networks.vue'
import Nodes from '@/features/node/Nodes.vue'
import Volumes from '@/features/volume/Volumes.vue'
import { containerApi } from '@/features/container/api'
import { imageApi } from '@/features/image/api'
import { networkApi } from '@/features/network/api'
import { nodesApi } from '@/features/node/api'
import { volumeApi } from '@/features/volume/api'
import { useContainerStore } from '@/features/container/store'
import { useImageStore } from '@/features/image/store'
import { useNetworkStore } from '@/features/network/store'
import { useNodesStore } from '@/features/node/store'
import { useVolumeStore } from '@/features/volume/store'

vi.mock('@xterm/xterm', () => ({ Terminal: vi.fn() }))
vi.mock('@/router', () => ({ default: {} }))
vi.mock('vue-router', () => ({ useRoute: () => ({ query: {} }), useRouter: () => ({}) }))

enableAutoUnmount(afterEach)
afterEach(() => vi.restoreAllMocks())

const rows = ['alpha', 'beta'].map(name => ({
  id: name, name, image: `${name}:latest`, tag: 'latest', state: 'exited', driver: 'test',
  address: 'localhost', status: 'online',
}))

const pages = [
  { name: 'containers', page: Containers, api: containerApi, store: useContainerStore, filtered: 'filteredContainers' },
  { name: 'images', page: Images, api: imageApi, store: useImageStore, filtered: 'filteredImages' },
  { name: 'networks', page: Networks, api: networkApi, store: useNetworkStore, filtered: 'filteredNetworks' },
  { name: 'nodes', page: Nodes, api: nodesApi, store: useNodesStore, filtered: 'filteredNodes' },
  { name: 'volumes', page: Volumes, api: volumeApi, store: useVolumeStore, filtered: 'filteredVolumes' },
] as const

it.each(pages)('$name filters on the first input event for typing, pasting and clearing', async ({ page, api, store, filtered }) => {
  const pinia = createPinia()
  vi.spyOn(api, 'list').mockResolvedValue(rows as never)
  const wrapper = mount(page as Component, {
    shallow: true,
    global: { plugins: [pinia], stubs: { Input: false } },
  })
  const state = store(pinia) as unknown as { searchQuery: string } & Record<typeof filtered, typeof rows>
  await flushPromises()
  const input = wrapper.get('input[data-slot="input"]')

  for (const [value, inputType, expected] of [
    ['a', 'insertText', ['alpha', 'beta']],
    ['alp', 'insertText', ['alpha']],
    ['beta', 'insertFromPaste', ['beta']],
    ['', 'deleteContentBackward', ['alpha', 'beta']],
  ] as const) {
    input.element.value = value
    await input.trigger('input', { inputType })
    expect(state.searchQuery).toBe(value)
    expect(state[filtered].map(row => row.name)).toEqual(expected)
  }
})
