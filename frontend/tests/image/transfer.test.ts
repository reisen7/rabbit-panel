import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { h } from 'vue'
import { createPinia } from 'pinia'
import { enableAutoUnmount, flushPromises, mount } from '@vue/test-utils'
import Images from '@/features/image/Images.vue'
import { imageApi } from '@/features/image/api'
import { FilePicker } from '@/components/ui/input'
import { TooltipProvider } from '@/components/ui/tooltip'
import { setTargetNodeId } from '@/features/node/targetNode'
import request from '@/utils/request'
import { useI18n } from '@/composables/useI18n'

const toastMock = vi.hoisted(() => ({ success: vi.fn(), error: vi.fn(), warning: vi.fn(), info: vi.fn() }))
const handleUnauthorizedMock = vi.hoisted(() => vi.fn())

vi.mock('@/composables/useToast', () => ({ useToast: () => toastMock, toast: toastMock }))
vi.mock('@/utils/request', () => ({
  default: { get: vi.fn(), post: vi.fn() },
  handleUnauthorized: handleUnauthorizedMock,
}))
vi.mock('@/router', () => ({ default: {} }))
vi.mock('vue-router', () => ({ useRoute: () => ({ query: {} }), useRouter: () => ({}) }))
vi.mock('@xterm/xterm', () => ({ Terminal: vi.fn() }))

enableAutoUnmount(afterEach)

const originalCreateObjectURL = URL.createObjectURL
const originalRevokeObjectURL = URL.revokeObjectURL

beforeEach(() => {
  vi.resetAllMocks()
  setTargetNodeId('worker-1')
})

afterEach(() => {
  vi.restoreAllMocks()
  URL.createObjectURL = originalCreateObjectURL
  URL.revokeObjectURL = originalRevokeObjectURL
  setTargetNodeId('')
})

function axiosError(status: number, data: unknown) {
  return {
    isAxiosError: true,
    message: `Request failed with status code ${status}`,
    response: { status, data },
  }
}

describe('image transfer API', () => {
  it('requests an image archive blob with the target node header and parses filename', async () => {
    const blob = new Blob(['tar-data'], { type: 'application/x-tar' })
    vi.mocked(request.post).mockResolvedValue({
      data: blob,
      headers: { 'content-disposition': 'attachment; filename="nginx_latest.tar"' },
    } as never)

    const result = await imageApi.exportImage('sha256:abc', 'nginx:latest')

    expect(result).toEqual({ blob, filename: 'nginx_latest.tar' })
    expect(request.post).toHaveBeenCalledWith('/images/export', { id: 'sha256:abc', name: 'nginx:latest' }, {
      headers: { 'X-Target-Node': 'worker-1' },
      responseType: 'blob',
      timeout: 10 * 60 * 1000,
      suppressErrorMessage: true,
    })
  })

  it('prefers RFC 5987 filename* and falls back to a sanitized archive name', async () => {
    vi.mocked(request.post).mockResolvedValueOnce({
      data: new Blob(['tar']),
      headers: { 'Content-Disposition': "attachment; filename=\"fallback.tar\"; filename*=UTF-8''my%20app%3Av1.tar" },
    } as never)
    expect((await imageApi.exportImage('sha256:abc')).filename).toBe('my app:v1.tar')

    vi.mocked(request.post).mockResolvedValueOnce({ data: new Blob(['tar']), headers: {} } as never)
    const fallback = await imageApi.exportImage('sha256:abc', 'registry.example.com/team/my app:v1')
    expect(fallback.filename).toBe('registry.example.com_team_my_app_v1.tar')

    vi.mocked(request.post).mockResolvedValueOnce({ data: new Blob(['tar']), headers: {} } as never)
    expect((await imageApi.exportImage('sha256:abc')).filename).toBe('sha256_abc.tar')
  })

  it('extracts JSON error detail from a Blob export failure', async () => {
    vi.mocked(request.post).mockRejectedValue(axiosError(500, new Blob([JSON.stringify({ error: 'docker daemon unavailable' })], { type: 'application/json' })))

    await expect(imageApi.exportImage('sha256:abc')).rejects.toThrow('docker daemon unavailable')
  })

  it('handles unauthorized export responses', async () => {
    vi.mocked(request.post).mockRejectedValue(axiosError(401, new Blob([JSON.stringify({ error: 'expired' })])))

    await expect(imageApi.exportImage('sha256:abc')).rejects.toBeTruthy()
    expect(handleUnauthorizedMock).toHaveBeenCalledOnce()
  })

  it('uploads multipart FormData to import and returns messages', async () => {
    vi.mocked(request.post).mockResolvedValue({
      data: { status: 'success', messages: ['Loaded image: nginx:latest'] },
    } as never)
    const file = new File(['tar'], 'nginx.tar', { type: 'application/x-tar' })

    const result = await imageApi.importImage(file)

    expect(result).toEqual({ messages: ['Loaded image: nginx:latest'] })
    const [url, body, config] = vi.mocked(request.post).mock.calls[0]!
    expect(url).toBe('/images/import')
    expect(body).toBeInstanceOf(FormData)
    expect((body as FormData).get('file')).toBe(file)
    expect(config).toEqual({
      headers: { 'X-Target-Node': 'worker-1' },
      timeout: 10 * 60 * 1000,
      suppressErrorMessage: true,
    })
    expect((config?.headers as Record<string, unknown>)?.['Content-Type']).toBeUndefined()
  })

  it('returns empty messages when the import response omits them and handles 401', async () => {
    vi.mocked(request.post).mockResolvedValueOnce({ data: { status: 'success' } } as never)
    expect(await imageApi.importImage(new File(['tar'], 'empty.tar'))).toEqual({ messages: [] })

    vi.mocked(request.post).mockRejectedValueOnce(axiosError(401, { error: 'expired' }))
    await expect(imageApi.importImage(new File(['tar'], 'empty.tar'))).rejects.toBeTruthy()
    expect(handleUnauthorizedMock).toHaveBeenCalledOnce()
  })
})

describe('images page transfer actions', () => {
  const rows = [
    { id: 'sha256:abc123', name: 'nginx', tag: 'latest', size: '10 MB', created: '', in_use: false, used_by: [], used_by_count: 0 },
  ]

  function mountImages() {
    const list = vi.spyOn(imageApi, 'list').mockResolvedValue(rows)
    const wrapper = mount({
      render: () => h(TooltipProvider, null, { default: () => h(Images) }),
    }, { global: { plugins: [createPinia()] } })
    return { wrapper, list }
  }

  it('downloads the archive when the row export action is clicked', async () => {
    const { wrapper } = mountImages()
    await flushPromises()
    const exportSpy = vi.spyOn(imageApi, 'exportImage').mockResolvedValue({
      blob: new Blob(['tar'], { type: 'application/x-tar' }),
      filename: 'nginx_latest.tar',
    })
    const createObjectURL = vi.fn(() => 'blob:image-archive')
    const revokeObjectURL = vi.fn()
    URL.createObjectURL = createObjectURL
    URL.revokeObjectURL = revokeObjectURL
    const downloads: Array<{ href: string; download: string }> = []
    vi.spyOn(HTMLAnchorElement.prototype, 'click').mockImplementation(function (this: HTMLAnchorElement) {
      downloads.push({ href: this.href, download: this.download })
    })
    const { t } = useI18n()

    await wrapper.get(`button[aria-label="${t('image.export')}"]`).trigger('click')
    await flushPromises()

    expect(exportSpy).toHaveBeenCalledWith('nginx:latest', 'nginx:latest')
    expect(createObjectURL).toHaveBeenCalledOnce()
    expect(downloads).toEqual([{ href: 'blob:image-archive', download: 'nginx_latest.tar' }])
    expect(revokeObjectURL).toHaveBeenCalledWith('blob:image-archive')
    expect(toastMock.success).toHaveBeenCalledWith(t('image.exportSuccess'))
    expect(toastMock.error).not.toHaveBeenCalled()
  })

  it.each(['', 'worker-1'])('blocks imports after Worker fallback while picking a file (final target: %s)', async finalNode => {
    const { wrapper } = mountImages()
    await flushPromises()
    const { t } = useI18n()
    await wrapper.findAll('button').find(button => button.text() === t('image.import'))!.trigger('click')
    setTargetNodeId('')
    setTargetNodeId(finalNode)
    wrapper.getComponent(FilePicker).vm.$emit('select', new File(['tar'], 'nginx.tar'))
    await flushPromises()
    expect(vi.mocked(request.post).mock.calls.some(([url]) => url === '/images/import')).toBe(false)
    expect(toastMock.warning).toHaveBeenCalledWith(t('image.importNodeChanged'))
  })

  it('imports a selected archive and refreshes the current node list', async () => {
    const { wrapper, list } = mountImages()
    await flushPromises()
    const importSpy = vi.spyOn(imageApi, 'importImage').mockResolvedValue({
      messages: ['Loaded image: nginx:latest'],
    })
    const { t } = useI18n()
    const file = new File(['tar'], 'nginx.tar', { type: 'application/x-tar' })

    await wrapper.findAll('button').find(button => button.text() === t('image.import'))!.trigger('click')
    wrapper.getComponent(FilePicker).vm.$emit('select', file)
    await flushPromises()

    expect(importSpy).toHaveBeenCalledWith(file, undefined, 'worker-1')
    expect(list).toHaveBeenCalledTimes(2)
    expect(list).toHaveBeenLastCalledWith(true)
    expect(toastMock.success).toHaveBeenCalledWith(t('image.importSuccessDetail', { detail: 'Loaded image: nginx:latest' }))
  })

  it('reports oversized import archives with the size-limit message', async () => {
    const { wrapper } = mountImages()
    await flushPromises()
    vi.spyOn(imageApi, 'importImage').mockRejectedValue(axiosError(413, { error: 'too large' }))
    const { t } = useI18n()

    await wrapper.findAll('button').find(button => button.text() === t('image.import'))!.trigger('click')
    wrapper.getComponent(FilePicker).vm.$emit('select', new File(['tar'], 'huge.tar'))
    await flushPromises()

    expect(toastMock.error).toHaveBeenCalledWith(t('image.importFileTooLarge'))
  })
})
