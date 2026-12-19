import { describe, expect, it, vi } from 'vitest'
import request from '@/utils/request'
import { saveNotifySettings, testWebhook, type NotifySettings } from '@/features/notify/api'
import { applyWebhookPreset, emptyWebhook, validateWebhook } from '@/features/notify/webhook'

vi.mock('@/utils/request', () => ({ default: { post: vi.fn() } }))

describe('Webhook settings', () => {
  it('validates the endpoint and JSON payload for save and test', () => {
    const config = emptyWebhook()
    expect(validateWebhook(config)).toBeUndefined()
    expect(validateWebhook(config, true)).toBe('notify.webhookInvalidUrl')
    expect(validateWebhook({ ...config, url: 'file:///test' })).toBe('notify.webhookInvalidUrl')
    expect(validateWebhook({ ...config, url: 'https://example.test', payload_template: '{"text":{{content}}}' }))
      .toBe('notify.webhookInvalidTemplate')
    expect(validateWebhook({ ...config, enabled: true, url: 'https://example.test' })).toBeUndefined()
  })

  it('applies an interoperable preset without changing the destination or secret', () => {
    const config = { ...emptyWebhook(), url: 'https://example.test', headers: { Authorization: '****' } }
    const preset = applyWebhookPreset(config, 'feishu')
    expect(preset).toMatchObject({ url: config.url, headers: config.headers, content_type: 'application/json' })
    expect(JSON.parse(preset.payload_template)).toEqual({
      msg_type: 'text', content: { text: '{{title}}\n{{content}}' },
    })
    expect(config.payload_template).toBe('')
  })

  it('sends blank for masked headers to keep the server-side value and tests only Webhook', () => {
    const config = {
      ...emptyWebhook(),
      url: ' https://example.test ',
      headers: { Authorization: '****', 'X-Secret': '' },
    }
    const saved = { ...config, url: 'https://example.test', headers: { Authorization: '', 'X-Secret': '' } }
    const settings = { enabled: false, webhook: config } as NotifySettings
    saveNotifySettings(settings)
    expect(request.post).toHaveBeenCalledWith('/settings/notify', { ...settings, webhook: saved })
    testWebhook(config)
    expect(request.post).toHaveBeenCalledWith('/settings/notify/test', { channel: 'webhook', webhook: saved }, { timeout: 20000 })
    expect(config.headers.Authorization).toBe('****')
  })
})
