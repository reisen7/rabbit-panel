import { afterEach, expect, it, vi } from 'vitest'
import request, { getErrorMessage } from '@/utils/request'
import { sshApi } from '@/features/node/sshApi'
import { getSftpHostKeyMismatch } from '@/features/node/sshKnownHosts'

vi.mock('@/router', () => ({ default: {} }))
afterEach(() => vi.restoreAllMocks())

it('reads saved fingerprints and deletes only the supplied host and port', async () => {
  const records = [{ host: '::1', port: 2222, key_type: 'ssh-ed25519', fingerprint: 'SHA256:example' }]
  const list = vi.spyOn(request, 'get').mockResolvedValueOnce({ data: records }).mockResolvedValueOnce({ data: null })
  const remove = vi.spyOn(request, 'delete').mockResolvedValue({ data: {} })
  await expect(sshApi.listKnownHosts()).resolves.toEqual(records)
  expect(list).toHaveBeenCalledWith('/ssh/known-hosts')
  await expect(sshApi.listKnownHosts()).resolves.toEqual([])
  await sshApi.deleteKnownHost('::1', 2222)
  expect(remove).toHaveBeenCalledWith('/ssh/known-hosts', { params: { host: '::1', port: 2222 } })
})

it('recognizes SFTP host-key errors but not other connection errors', async () => {
  const message = 'SSH 主机密钥变更警告：请检查指纹'
  const data = { error: message, code: 'SSH_HOST_KEY_MISMATCH', host: 'example.com', port: 2222, got: 'SHA256:new' }
  expect(getErrorMessage(data)).toBe(message)
  await expect(getSftpHostKeyMismatch({ response: { data } })).resolves.toMatchObject({ host: 'example.com', port: 2222, got: 'SHA256:new' })
  await expect(getSftpHostKeyMismatch(new Error('known-hosts: key mismatch'))).resolves.toBeNull()
  await expect(getSftpHostKeyMismatch({ response: { data: { error: message } } })).resolves.toBeNull()
  await expect(getSftpHostKeyMismatch(new Error('connection refused'))).resolves.toBeNull()
})
