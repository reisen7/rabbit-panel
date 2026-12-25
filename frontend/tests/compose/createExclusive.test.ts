import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import request, { handleUnauthorized } from '@/utils/request'
import { setTargetNodeId, getTargetNodeId } from '@/features/node/targetNode'
import {
  composeApi,
  ComposeExclusiveUnsupported,
  ComposeProjectExists,
  ComposeSaveUnconfirmed,
  ComposeUnauthorized,
} from '@/features/compose/api'

vi.mock('@/utils/request', () => ({
  default: { post: vi.fn(), get: vi.fn() },
  handleUnauthorized: vi.fn(),
}))

function axiosError(status?: number, data?: unknown, message = 'Request failed') {
  return {
    isAxiosError: true,
    message,
    response: status === undefined ? undefined : { status, data },
  }
}

beforeEach(() => {
  vi.mocked(request.post).mockReset()
  vi.mocked(handleUnauthorized).mockReset()
  setTargetNodeId('')
})

afterEach(() => {
  setTargetNodeId('')
})

describe('composeApi.createExclusive', () => {
  it('sends an explicit empty X-Target-Node for Master even when a worker is selected', async () => {
    setTargetNodeId('worker-1')
    vi.mocked(request.post).mockResolvedValueOnce({
      data: { status: 'success', created: true },
    })

    await composeApi.createExclusive({
      name: 'web-export',
      content: 'services:\n  web:\n    image: nginx\n',
      nodeId: '',
    })

    expect(request.post).toHaveBeenCalledWith(
      '/compose/create-exclusive',
      { name: 'web-export', content: 'services:\n  web:\n    image: nginx\n' },
      expect.objectContaining({
        headers: { 'X-Target-Node': '' },
        suppressErrorMessage: true,
      }),
    )
    expect(getTargetNodeId()).toBe('worker-1')
  })

  it('sends the selected worker node verbatim', async () => {
    setTargetNodeId('master-default')
    vi.mocked(request.post).mockResolvedValueOnce({
      data: { status: 'success', created: true },
    })

    await composeApi.createExclusive({ name: 'app', content: 'services: {}', nodeId: 'worker-7' })

    expect(request.post.mock.calls[0]?.[2]).toMatchObject({
      headers: { 'X-Target-Node': 'worker-7' },
    })
  })

  it('resolves only when status is success and created is true', async () => {
    vi.mocked(request.post).mockResolvedValueOnce({
      data: { status: 'success', created: true },
    })
    await expect(
      composeApi.createExclusive({ name: 'app', content: 'services: {}', nodeId: '' }),
    ).resolves.toBeUndefined()
  })

  it('treats a 200 response without created: true as unconfirmed', async () => {
    vi.mocked(request.post).mockResolvedValueOnce({ data: { status: 'success' } })
    await expect(
      composeApi.createExclusive({ name: 'app', content: 'services: {}', nodeId: '' }),
    ).rejects.toBeInstanceOf(ComposeSaveUnconfirmed)
  })

  it('maps 409 and compose_project_exists code to ComposeProjectExists', async () => {
    vi.mocked(request.post).mockRejectedValueOnce(
      axiosError(409, { code: 'compose_project_exists', error: 'Compose project already exists' }),
    )
    await expect(
      composeApi.createExclusive({ name: 'app', content: 'services: {}', nodeId: '' }),
    ).rejects.toBeInstanceOf(ComposeProjectExists)

    vi.mocked(request.post).mockRejectedValueOnce(
      axiosError(400, { code: 'compose_project_exists' }),
    )
    await expect(
      composeApi.createExclusive({ name: 'app', content: 'services: {}', nodeId: '' }),
    ).rejects.toThrow('Compose project already exists')
  })

  it.each([404, 405])('maps %s to ComposeExclusiveUnsupported', async (status) => {
    vi.mocked(request.post).mockRejectedValueOnce(axiosError(status, { error: 'not found' }))
    await expect(
      composeApi.createExclusive({ name: 'app', content: 'services: {}', nodeId: 'worker-1' }),
    ).rejects.toBeInstanceOf(ComposeExclusiveUnsupported)
  })

  it.each([502, 503])('maps %s gateway errors to ComposeSaveUnconfirmed', async (status) => {
    vi.mocked(request.post).mockRejectedValueOnce(axiosError(status, { error: 'bad gateway' }))
    await expect(
      composeApi.createExclusive({ name: 'app', content: 'services: {}', nodeId: '' }),
    ).rejects.toBeInstanceOf(ComposeSaveUnconfirmed)
  })

  it('maps a network error without a response to ComposeSaveUnconfirmed', async () => {
    vi.mocked(request.post).mockRejectedValueOnce(axiosError(undefined, undefined, 'Network Error'))
    await expect(
      composeApi.createExclusive({ name: 'app', content: 'services: {}', nodeId: '' }),
    ).rejects.toBeInstanceOf(ComposeSaveUnconfirmed)
  })

  it('maps 401 to handleUnauthorized and ComposeUnauthorized', async () => {
    vi.mocked(request.post).mockRejectedValueOnce(axiosError(401, { error: 'unauthorized' }))
    await expect(
      composeApi.createExclusive({ name: 'app', content: 'services: {}', nodeId: '' }),
    ).rejects.toBeInstanceOf(ComposeUnauthorized)
    expect(handleUnauthorized).toHaveBeenCalledOnce()
  })

  it('surfaces explicit server error messages', async () => {
    vi.mocked(request.post).mockRejectedValueOnce(axiosError(500, { error: 'disk full' }))
    await expect(
      composeApi.createExclusive({ name: 'app', content: 'services: {}', nodeId: '' }),
    ).rejects.toThrow('disk full')
  })
})
