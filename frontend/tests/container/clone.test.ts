import { afterEach, describe, expect, it, vi } from 'vitest'
import { createPinia } from 'pinia'
import { DOMWrapper, enableAutoUnmount, flushPromises, mount } from '@vue/test-utils'
import ContainerActions from '@/features/container/components/ContainerActions.vue'
import { useI18n } from '@/composables/useI18n'
import {
  buildCloneFormFromInspect,
  buildCloneName,
  type ContainerInspect,
} from '@/features/container/clone'
import type { ContainerInfo } from '@/features/container/types'

enableAutoUnmount(afterEach)
afterEach(() => {
  vi.restoreAllMocks()
})

function inspectFixture(overrides: Partial<ContainerInspect> = {}): ContainerInspect {
  return {
    revision: 'rev-1',
    isSelf: false,
    autoRemove: false,
    id: 'abc123',
    fullId: 'abc1234567890',
    name: '/web',
    image: 'nginx:latest',
    imageId: 'sha256:img',
    created: '',
    started: '',
    finished: '',
    state: 'running',
    running: true,
    paused: false,
    pid: 1,
    exitCode: 0,
    platform: 'linux',
    hostname: 'web',
    domainname: '',
    networkMode: 'bridge',
    ports: [],
    dns: [],
    dnsSearch: [],
    extraHosts: [],
    macAddress: '',
    ipAddress: '',
    gateway: '',
    volumes: [],
    workingDir: '',
    readOnly: false,
    env: [],
    cmd: null,
    entrypoint: null,
    user: '',
    tty: false,
    stdin: false,
    restart: 'no',
    restartMaxRetry: 0,
    memory: 0,
    memorySwap: 0,
    memoryRes: 0,
    cpus: 0,
    cpuShares: 0,
    cpusetCpus: '',
    cpusetMems: '',
    cpuPeriod: 0,
    cpuQuota: 0,
    pidsLimit: 0,
    oomKillDisable: false,
    privileged: false,
    capAdd: null,
    capDrop: null,
    securityOpt: [],
    labels: {},
    logDriver: '',
    logOptions: {},
    ...overrides,
  }
}

function containerRow(id = 'abc123', name = 'web'): ContainerInfo {
  return { id, name, image: 'nginx', state: 'running', status: '', ports: '', memory: '', created: '' }
}

describe('buildCloneName', () => {
  it.each([
    ['nginx', 'nginx-copy'],
    ['/web', 'web-copy'],
    ['web-copy', 'web-copy-2'],
    ['web-copy-2', 'web-copy-3'],
    ['/web-copy-9', 'web-copy-10'],
    ['  /spaced  ', 'spaced-copy'],
    ['', ''],
    ['/', ''],
    ['   ', ''],
  ])('maps %j to %j', (input, expected) => {
    expect(buildCloneName(input)).toBe(expected)
  })
})

describe('buildCloneFormFromInspect', () => {
  it('clears host ports, deduplicates dual-stack mappings and counts cleared bindings', () => {
    const result = buildCloneFormFromInspect(inspectFixture({
      name: '/web',
      image: 'nginx:1.27',
      ports: [
        { host: '8080', container: '80/tcp', hostIP: '0.0.0.0' },
        { host: '8080', container: '80/tcp', hostIP: '::' },
        { host: '', container: '443/tcp', hostIP: '' },
        { host: '5353', container: '53/udp', hostIP: '' },
        { host: '1', container: '', hostIP: '' },
      ],
    }))
    expect(result.form.ports).toEqual([
      { host: '', container: '80/tcp' },
      { host: '', container: '443/tcp' },
      { host: '', container: '53/udp' },
    ])
    expect(result.clearedHostPortsCount).toBe(2)
    expect(result.form.name).toBe('web-copy')
    expect(result.form.image).toBe('nginx:1.27')
  })

  it('maps mounts and volumes without duplicating targets or keeping unsupported mounts', () => {
    const result = buildCloneFormFromInspect(inspectFixture({
      mounts: [
        { type: 'bind', source: '/srv/data', destination: '/data' },
        { type: 'volume', source: 'cache', target: '/cache' },
        { type: 'tmpfs', source: 'tmpfs-source', destination: '/tmp' },
        { type: 'bind', source: '', destination: '/empty' },
      ],
      exportDetails: {
        devices: [], networks: [], healthcheck: null, exposedPorts: [], publishAllPorts: false,
        memoryBytes: '0', memorySwapBytes: '0', memoryReservationBytes: '0', volumesFrom: [], tmpfs: {},
        mounts: [{ type: 'bind', source: '/srv/config', target: '/config', readOnly: true }],
      },
      volumes: [
        { host: '/srv/data', container: '/data', mode: 'rw' },
        { host: '/srv/logs', container: '/logs', mode: 'rw' },
        { host: '', container: '/skip', mode: 'rw' },
      ],
    }))
    expect(result.form.volumes).toEqual([
      { host: '/srv/data', container: '/data' },
      { host: 'cache', container: '/cache' },
      { host: '/srv/config', container: '/config', readOnly: true },
      { host: '/srv/logs', container: '/logs' },
    ])
  })

  it('preserves readOnly mounts from mode="ro" through prepareContainerCreate', async () => {
    const { prepareContainerCreate } = await import('@/features/container/createForm')
    const result = buildCloneFormFromInspect(inspectFixture({
      volumes: [{ host: '/etc/localtime', container: '/etc/localtime', mode: 'ro' }],
    }))
    expect(result.form.volumes).toEqual([
      { host: '/etc/localtime', container: '/etc/localtime', readOnly: true },
    ])
    const prepared = prepareContainerCreate(result.form)
    expect('payload' in prepared).toBe(true)
    if ('payload' in prepared) {
      expect(prepared.payload.volumes).toEqual([
        { host: '/etc/localtime', container: '/etc/localtime', readOnly: true },
      ])
    }
  })

  it('splits string env entries on the first equals and skips empty keys', () => {
    const result = buildCloneFormFromInspect(inspectFixture({
      env: [
        { key: 'MYSQL_ROOT_PASSWORD', value: 'abc=123' },
        'PLAIN=value=with=equals',
        'FLAG=',
        '=missing-key',
        { key: '', value: 'skip' },
      ],
    }))
    expect(result.form.envs).toEqual([
      { key: 'MYSQL_ROOT_PASSWORD', value: 'abc=123' },
      { key: 'PLAIN', value: 'value=with=equals' },
      { key: 'FLAG', value: '' },
    ])
  })

  it('selects the first usable network and falls back to bridge', () => {
    expect(buildCloneFormFromInspect(inspectFixture({
      networks: ['', 'default', 'app-net'],
    })).form.network).toBe('app-net')

    expect(buildCloneFormFromInspect(inspectFixture({
      networkMode: 'default',
      exportDetails: {
        devices: [], networks: [{ name: '', aliases: [] }, { name: 'backend', aliases: [] }],
        mounts: [], healthcheck: null, exposedPorts: [], publishAllPorts: false,
        memoryBytes: '0', memorySwapBytes: '0', memoryReservationBytes: '0', volumesFrom: [], tmpfs: {},
      },
    })).form.network).toBe('backend')

    expect(buildCloneFormFromInspect(inspectFixture({ networkMode: '' })).form.network).toBe('bridge')
    expect(buildCloneFormFromInspect(inspectFixture({ networkMode: 'host' })).form.network).toBe('host')
  })

  it('maps restart policy with validation and exportDetails fallback', () => {
    expect(buildCloneFormFromInspect(inspectFixture({ restart: 'always' })).form.restart).toBe('always')
    expect(buildCloneFormFromInspect(inspectFixture({
      restart: 'no',
      restartPolicy: 'unless-stopped',
    })).form.restart).toBe('unless-stopped')
    expect(buildCloneFormFromInspect(inspectFixture({
      restart: 'no',
      exportDetails: {
        devices: [], networks: [], mounts: [], healthcheck: null, exposedPorts: [], publishAllPorts: false,
        memoryBytes: '0', memorySwapBytes: '0', memoryReservationBytes: '0', volumesFrom: [], tmpfs: {},
        restartPolicy: 'on-failure',
      },
    })).form.restart).toBe('on-failure')
    expect(buildCloneFormFromInspect(inspectFixture({
      restart: 'on-failure:3',
    })).form.restart).toBe('no')
  })
})

describe('ContainerActions clone action', () => {
  it('emits clone with id and name from the desktop icon toolbar', async () => {
    const { t } = useI18n()
    const wrapper = mount(ContainerActions, {
      props: { container: containerRow('abc123', 'web') },
      global: { plugins: [createPinia()] },
    })
    const clone = wrapper.findAll('button').find(
      button => button.attributes('aria-label') === t('container.clone'),
    )
    expect(clone).toBeTruthy()
    await clone!.trigger('click')
    expect(wrapper.emitted('clone')).toEqual([['abc123', 'web']])
  })

  it('emits clone with id and name from the compact dropdown menu', async () => {
    const { t } = useI18n()
    const wrapper = mount(ContainerActions, {
      props: { container: containerRow('abc123', 'web'), compact: true },
      global: { plugins: [createPinia()] },
      attachTo: document.body,
    })
    await wrapper.get('button').trigger('keydown', { key: 'Enter' })
    await flushPromises()
    const menu = new DOMWrapper(document.querySelector('[role="menu"]')!)
    const clone = menu.findAll('[role="menuitem"]').find(item => item.text().includes(t('container.clone')))!
    await clone.trigger('click')
    await flushPromises()
    expect(wrapper.emitted('clone')).toEqual([['abc123', 'web']])
  })
})
