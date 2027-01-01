import request from '@/utils/request'
import { webhookRequest } from './webhook'

export interface WebhookConfig {
  enabled: boolean
  url: string
  method: 'POST' | 'PUT'
  content_type: string
  headers?: Record<string, string>
  payload_template: string
  allow_private: boolean
}

export interface HostAlertRules {
  cpu_enabled: boolean
  cpu_threshold: number
  memory_enabled: boolean
  memory_threshold: number
  disk_enabled: boolean
  disk_threshold: number
  sustain_minutes: number
  node_offline: boolean
}

export interface NotifySettings {
  host_rules?: HostAlertRules
  webhook?: WebhookConfig
  enabled: boolean
  token?: string
  token_mask: string
  has_token: boolean
  all_containers: boolean
  containers: string[]
  exit_nonzero: boolean
  unhealthy: boolean
  restart_storm: boolean
  recovery: boolean
  cooldown_minutes: number
}

export interface NotifyAlertRecord {
  id: number
  node_id: string
  node_name: string
  container_id: string
  container_name: string
  event_type: 'exit_nonzero' | 'unhealthy' | 'restart_storm' | 'recovery' | string
  title: string
  content: string
  status: 'sent' | 'failed' | string
  error_message?: string
  created_at: string
}

export function getNotifySettings() {
  return request.get<NotifySettings>('/settings/notify')
}

export function saveNotifySettings(data: NotifySettings) {
  return request.post<NotifySettings>('/settings/notify', data.webhook ? { ...data, webhook: webhookRequest(data.webhook) } : data)
}

export function testNotify(token: string) {
  return request.post('/settings/notify/test', { token }, { timeout: 20000 })
}

export function testWebhook(config: WebhookConfig) {
  return request.post('/settings/notify/test', { channel: 'webhook', webhook: webhookRequest(config) }, { timeout: 20000 })
}

export function getNotifyHistory(limit = 50) {
  return request.get<NotifyAlertRecord[]>('/settings/notify/history', { params: { limit } })
}

export function clearNotifyHistory() {
  return request.delete('/settings/notify/history')
}

export function errorText(error: unknown, fallback: string) {
  const data = (error as { response?: { data?: { error?: string } } })?.response?.data?.error
  return data || fallback
}
