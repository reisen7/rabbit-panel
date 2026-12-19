import type { WebhookConfig } from './api'

export const webhookHeaderMask = '****'

export function emptyWebhook(): WebhookConfig {
  return {
    enabled: false,
    url: '',
    method: 'POST',
    content_type: 'application/json',
    headers: {},
    payload_template: '',
    allow_private: false,
  }
}

export const webhookPresets = {
  generic: {
    title: '{{title}}', content: '{{content}}', level: '{{level}}', event: '{{event}}',
    node: '{{node}}', container: '{{container}}', timestamp: '{{time}}',
  },
  wecom: { msgtype: 'text', text: { content: '{{title}}\n{{content}}' } },
  dingtalk: { msgtype: 'text', text: { content: '{{title}}\n{{content}}' } },
  feishu: { msg_type: 'text', content: { text: '{{title}}\n{{content}}' } },
}

export function applyWebhookPreset(config: WebhookConfig, preset: keyof typeof webhookPresets): WebhookConfig {
  return { ...config, content_type: 'application/json', payload_template: JSON.stringify(webhookPresets[preset], null, 2) }
}

export function validateWebhook(config: WebhookConfig, testing = false) {
  if (config.enabled || testing || config.url.trim()) {
    try {
      const url = new URL(config.url.trim())
      if (!/^https?:\/\//i.test(config.url.trim()) || !url.hostname || url.username || url.password || url.hash) {
        return 'notify.webhookInvalidUrl'
      }
    } catch {
      return 'notify.webhookInvalidUrl'
    }
  }
  if (config.payload_template.trim()) {
    try {
      JSON.parse(config.payload_template)
    } catch {
      return 'notify.webhookInvalidTemplate'
    }
  }
  if (Object.keys(config.headers ?? {}).some(name => !/^[!#$%&'*+.^_`|~0-9A-Za-z-]+$/.test(name))) {
    return 'notify.webhookInvalidHeader'
  }
  return undefined
}

export function webhookRequest(config: WebhookConfig): WebhookConfig {
  return {
    ...config,
    url: config.url.trim(),
    headers: Object.fromEntries(Object.entries(config.headers ?? {}).map(([name, value]) => [
      name, value === webhookHeaderMask || !value.trim() ? '' : value,
    ])),
  }
}
