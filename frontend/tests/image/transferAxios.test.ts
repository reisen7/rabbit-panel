import { afterEach, describe, expect, it, vi } from 'vitest'
import type { InternalAxiosRequestConfig } from 'axios'
import request from '@/utils/request'
import { imageApi } from '@/features/image/api'
import { setTargetNodeId } from '@/features/node/targetNode'

vi.mock('@/router', () => ({ default: { currentRoute: { value: { name: 'images', fullPath: '/images' } }, replace: vi.fn() } }))

describe('imageApi.importImage real Axios FormData transformation', () => {
  const originalAdapter = request.defaults.adapter

  afterEach(() => {
    request.defaults.adapter = originalAdapter
    setTargetNodeId('')
  })

  it.each(['worker-1', ''])('keeps the explicit target %s even if Axios sees another Worker', async target => {
    setTargetNodeId('worker-2')
    const adapter = vi.fn(async (config: InternalAxiosRequestConfig) => ({
      data: {}, status: 200, statusText: 'OK', headers: {}, config,
    }))
    request.defaults.adapter = adapter
    await imageApi.importImage(new File(['tar'], 'image.tar'), undefined, target)
    expect(adapter.mock.calls[0]![0].headers.get('X-Target-Node')).toBe(target)
  })

  it('sends real FormData without inheriting application/json Content-Type', async () => {
    setTargetNodeId('worker-2')
    let capturedConfig: InternalAxiosRequestConfig | undefined
    request.defaults.adapter = async (config) => {
      capturedConfig = config
      return {
        data: { status: 'success', messages: ['Loaded image: nginx:alpine'] },
        status: 200,
        statusText: 'OK',
        headers: {},
        config,
      }
    }

    const file = new File([new Uint8Array([1, 2, 3])], 'nginx.tar', { type: 'application/x-tar' })
    const result = await imageApi.importImage(file)

    expect(result).toEqual({ messages: ['Loaded image: nginx:alpine'] })
    expect(capturedConfig).toBeDefined()
    expect(capturedConfig?.data).toBeInstanceOf(FormData)
    expect((capturedConfig?.data as FormData).get('file')).toBe(file)
    expect(capturedConfig?.headers?.get('X-Target-Node')).toBe('worker-2')
    const contentType = String(capturedConfig?.headers?.get('Content-Type') ?? '')
    expect(contentType.toLowerCase()).not.toContain('application/json')
  })
})
