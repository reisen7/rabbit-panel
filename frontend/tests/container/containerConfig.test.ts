import { describe, expect, it } from 'vitest'
import { buildSaveRequest, makeDraft, mergeEnv, planChanges } from '@/features/container/config'
import cases from '../../../backend/model/container/testdata/container_changes.json'
import type { ContainerChanges } from '@/features/container/types'

function fixture(): Parameters<typeof makeDraft>[0] {
  return {
    fullId: 'full-id', name: 'web', revision: 'v1', isSelf: false, autoRemove: false, image: 'web:1', hostname: 'app',
    networkMode: 'frontend', ports: [{ container: '53/udp', host: '5353', hostIP: '127.0.0.1' }],
    volumes: [{ host: '/srv/www', container: '/data', mode: 'ro', original: '/data' }],
    env: [{ key: 'A', value: 'hidden' }], memory: 64, cpus: 1, restart: 'on-failure',
    privileged: true, user: '', capAdd: null, capDrop: ['ALL'], cmd: ['echo', 'a b'],
    entrypoint: null, workingDir: '/',
  }
}

describe('container configuration', () => {
  it('normalizes null Docker arrays without marking untouched fields dirty', () => {
    const c = fixture()
    const d = makeDraft(c)
    expect(planChanges(c, d).rows).toEqual([])
    d.name = 'web-2'
    d.memory = 128
    d.restart = 'always'
    expect(planChanges(c, d)).toMatchObject({
      recreate: false, blocked: false, error: '', changes: { name: 'web-2', memory: 128, restart: 'always' },
    })
  })

  it('classifies removing limits as structural and protects the panel', () => {
    const c = fixture()
    c.isSelf = true
    const d = makeDraft(c)
    d.cpus = 0.5
    expect(planChanges(c, d).blocked).toBe(false)
    d.cpus = 0
    expect(planChanges(c, d)).toMatchObject({ recreate: true, blocked: true })
    d.cpus = 1
    d.memory = 0
    expect(planChanges(c, d).blocked).toBe(true)
  })

  it('retains the source snapshot when changing port protocol or volume mode', () => {
    const c = fixture()
    const d = makeDraft(c)
    d.ports[0]!.protocol = 'tcp'
    d.volumes[0]!.mode = 'rw'
    d.privileged = false
    d.capDrop = ''
    const p = planChanges(c, d)
    expect(p.recreate).toBe(true)
    expect(p.changes).toEqual({
      ports: [{ hostIP: '127.0.0.1', host: '5353', container: '53/tcp' }],
      volumes: [{ ...c.volumes[0], mode: 'rw' }], privileged: false, capDrop: [],
    })
    expect(c.volumes[0]!.mode).toBe('ro')
    expect(c.ports[0]!.container).toBe('53/udp')
  })

  it('merges variables atomically, retaining equals signs and hiding values in the diff', () => {
    const c = fixture()
    const d = makeDraft(c)
    expect(mergeEnv(d.env, 'A=changed\nbad')).toBeNull()
    expect(d.env).toEqual(c.env)
    d.env = mergeEnv(d.env, 'A=new=secret\r\n# note\r\nB=')!
    expect(d.env).toEqual([{ key: 'A', value: 'new=secret' }, { key: 'B', value: '' }])
    const p = planChanges(c, d)
    expect(JSON.stringify(p.rows)).not.toMatch(/hidden|secret/)
    expect(p.rows[0]?.after).toContain('A')
    d.env = []
    expect(planChanges(c, d).changes).toEqual({ env: [] })
  })

  it('preserves argument boundaries and rejects invalid JSON, ports and mounts', () => {
    const c = fixture()
    const d = makeDraft(c)
    d.cmd = '["echo", "a b", ""]'
    expect(planChanges(c, d).changes.cmd).toEqual(['echo', 'a b', ''])
    d.cmd = '[1]'
    expect(planChanges(c, d).error).toBe('invalidArgs')
    d.cmd = '[]'
    d.ports[0]!.host = '65536'
    expect(planChanges(c, d).error).toBe('invalidPort')
    d.network = 'host'
    expect(planChanges(c, d).error).toBe('noPorts')
    d.ports = []
    d.volumes[0]!.container = 'relative'
    expect(planChanges(c, d).error).toBe('invalidVolume')
  })
})

describe('recreation contract shared with Go', () => {
  it.each(cases)('$name', ({ changes, requiresRecreation }) => {
    const original = fixture()
    const edited = { ...original, ...changes }
    const patch: ContainerChanges = changes
    if (patch.network !== undefined) edited.networkMode = patch.network

    const plan = planChanges(original, makeDraft(edited))
    expect(plan.error).toBe('')
    expect(plan.changes).toEqual(changes)
    expect(plan.recreate).toBe(requiresRecreation)
    expect(buildSaveRequest(original, plan)).toEqual({
      container_id: 'full-id', revision: 'v1', changes, confirm_recreate: requiresRecreation,
    })
  })
})

describe('editor safeguards', () => {
  it('treats a blank number input as invalid rather than a request to remove limits', () => {
    const original = fixture()
    const draft = makeDraft(original)
    Object.assign(draft, { memory: '' })
    expect(planChanges(original, draft).error).toBe('invalidResource')
  })

  it('blocks changes with no revision and restricts auto-remove to live updates', () => {
    const original = fixture()
    const draft = makeDraft(original)
    draft.name = 'web-2'
    expect(planChanges({ ...original, revision: '' }, draft).blocked).toBe(true)
    original.autoRemove = true
    expect(planChanges(original, draft).blocked).toBe(false)
    draft.image = 'web:2'
    expect(planChanges(original, draft).blocked).toBe(true)
  })
})
