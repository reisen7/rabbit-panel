import { afterEach, expect, it, vi } from 'vitest'
import { createPinia } from 'pinia'
import { DOMWrapper, enableAutoUnmount, flushPromises, mount } from '@vue/test-utils'
import { createMemoryHistory, createRouter } from 'vue-router'
import CreateContainerDialog from '@/features/container/components/CreateContainerDialog.vue'
import ContainerCreateTaskFloat from '@/features/container/components/ContainerCreateTaskFloat.vue'
import { prepareContainerCreate } from '@/features/container/createForm'
import { useContainerCreateStore, type ContainerCreateForm } from '@/features/container/createStore'
import { setTargetNodeId } from '@/features/node/targetNode'

const empty = (): ContainerCreateForm => ({
  image: 'nginx:latest', name: '', restart: 'no', network: 'bridge', ports: [], volumes: [], envs: [],
})

enableAutoUnmount(afterEach)
afterEach(() => {
  vi.restoreAllMocks()
  setTargetNodeId('')
})

it.each([
  { host: '0', container: '80' }, { host: '65536', container: '80' },
  { host: '80', container: '65536/udp' }, { host: '80', container: '0' },
  { host: '3.5', container: '80' }, { host: '', container: '80' },
])('rejects invalid port mapping %j', (mapping) => {
  expect(prepareContainerCreate({ ...empty(), ports: [mapping] })).toEqual({ error: 'invalidCreatePort' })
})

it.each([{ host: '/data', container: '' }, { host: ' ', container: '/data' }])('rejects incomplete mount %j', (volume) => {
  expect(prepareContainerCreate({ ...empty(), volumes: [volume] })).toEqual({ error: 'incompleteCreateMount' })
})

it('skips blank rows and preserves valid port boundaries and protocols', () => {
  expect(prepareContainerCreate({
    ...empty(),
    ports: [{ host: '1', container: '65535/udp' }, { host: ' ', container: '' }],
    volumes: [{ host: '', container: '' }],
  })).toMatchObject({ payload: { ports: [{ host: '1', container: '65535/udp' }], volumes: [] } })
})

it('binds on dialog open and labels a restored submission with the original node', async () => {
  const pinia = createPinia()
  setTargetNodeId('worker-a')
  const store = useContainerCreateStore(pinia)
  const dialog = mount(CreateContainerDialog, {
    props: { visible: true, initialImage: 'nginx:latest' },
    global: { plugins: [pinia] },
    attachTo: document.body,
  })
  expect(store.targetNodeId).toBe('worker-a')
  store.lastForm = empty()
  store.minimize()
  await dialog.setProps({ visible: false })
  setTargetNodeId('worker-b')
  store.restore()
  await dialog.setProps({ visible: true })
  await flushPromises()

  const content = new DOMWrapper(document.querySelector('[role="dialog"]')!)
  expect(content.get('[role="status"]').text()).toContain('worker-a')
  expect(content.get('[role="status"]').text()).toContain('worker-b')
  const submit = content.findAll('button').find(button => button.text().includes('worker-a'))!
  const start = vi.spyOn(store, 'start').mockResolvedValue()
  await submit.trigger('click')
  expect(start).toHaveBeenCalledOnce()
  expect(store.targetNodeId).toBe('worker-a')
})

it('restores from the floating task only after navigation reaches Containers', async () => {
  const pinia = createPinia()
  setTargetNodeId('worker-a')
  const store = useContainerCreateStore(pinia)
  store.bindTargetNode()
  store.streamLogs.push({ type: 'log', message: 'Pulling image' })
  store.minimize()
  setTargetNodeId('worker-b')
  const route = { template: '<div />' }
  const router = createRouter({ history: createMemoryHistory(), routes: [
    { path: '/images', component: route },
    { path: '/containers', name: 'containers', component: route },
  ] })
  await router.push('/images')
  let finish!: () => void
  router.beforeEach(() => new Promise<void>(resolve => { finish = resolve }))
  const card = mount(ContainerCreateTaskFloat, { global: { plugins: [pinia, router] } })
  expect(card.text()).toContain('worker-a')
  await card.get('div.cursor-pointer').trigger('click')
  await flushPromises()
  expect(store.minimized).toBe(true)
  expect(store.restorePending).toBe(false)
  finish()
  await flushPromises()
  expect(router.currentRoute.value.name).toBe('containers')
  expect(store.restorePending).toBe(true)
  expect(store.targetNodeId).toBe('worker-a')
})
