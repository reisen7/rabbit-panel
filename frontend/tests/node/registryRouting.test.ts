import { afterEach, expect, it, vi } from 'vitest'
import request from '@/utils/request'
import { registryApi } from '@/features/registry/api'
import { setTargetNodeId } from '@/features/node/targetNode'

vi.mock('@/router', () => ({ default: {} }))

const originalAdapter = request.defaults.adapter
afterEach(() => {
  request.defaults.adapter = originalAdapter
  setTargetNodeId('')
})

it('routes Registry page to the selected Worker but Docker Config to Master', async () => {
  const targets: unknown[] = []
  request.defaults.adapter = async (config) => {
    targets.push(config.headers.get('X-Target-Node'))
    return { data: [], status: 200, statusText: 'OK', headers: {}, config }
  }

  setTargetNodeId('worker-1')
  await registryApi.list()
  await registryApi.list('')
  await registryApi.list()
  expect(targets).toEqual(['worker-1', '', 'worker-1'])
})
