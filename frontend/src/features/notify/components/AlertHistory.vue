<script setup lang="ts">
import { onMounted, onUnmounted, ref } from 'vue'
import { RouterLink } from 'vue-router'
import { History, RefreshCw, Sparkles, Trash2 } from 'lucide-vue-next'
import { useI18n } from '@/composables/useI18n'
import { useToast } from '@/composables/useToast'
import { useConfirm } from '@/composables/useConfirm'
import { Badge } from '@/components/ui/badge'
import { Button } from '@/components/ui/button'
import { Card, CardContent, CardDescription, CardHeader, CardTitle } from '@/components/ui/card'
import { clearNotifyHistory, getNotifyHistory, type NotifyAlertRecord, errorText } from '../api'
import { containerLocation } from '@/features/container/location'
import { useAgentStore } from '@/features/agent/store'
import { useDiagnosis } from '@/features/agent/useDiagnosis'

const { t } = useI18n()
const toast = useToast()
const { confirm } = useConfirm()
const agentStore = useAgentStore()
const { diagnoseAlert, cancelPreparation } = useDiagnosis()
const historyLoading = ref(false)
const clearingHistory = ref(false)
const alertHistory = ref<NotifyAlertRecord[]>([])

async function loadHistory() {
  historyLoading.value = true
  try {
    const { data } = await getNotifyHistory(50)
    alertHistory.value = Array.isArray(data) ? data : []
  } catch (error) {
    toast.error(errorText(error, t('notify.historyLoadFailed')))
  } finally {
    historyLoading.value = false
  }
}

async function handleClearHistory() {
  const ok = await confirm({
    destructive: true,
    description: t('notify.historyClearConfirm'),
    confirmText: t('common.confirm'),
    cancelText: t('common.cancel'),
  })
  if (!ok) return
  clearingHistory.value = true
  try {
    await clearNotifyHistory()
    alertHistory.value = []
    toast.success(t('notify.historyCleared'))
  } catch (error) {
    toast.error(errorText(error, t('notify.historyClearFailed')))
  } finally {
    clearingHistory.value = false
  }
}

const HOST_OR_NODE_EVENT_TYPES = new Set([
  'host_cpu', 'host_memory', 'host_disk', 'node_offline', 'host_recovery', 'node_online',
])

function isHostOrNodeAlert(eventType: string): boolean {
  return HOST_OR_NODE_EVENT_TYPES.has(eventType)
}

function eventTypeLabel(eventType: string): string {
  switch (eventType) {
    case 'exit_nonzero':
      return t('notify.eventExit')
    case 'unhealthy':
      return t('notify.eventUnhealthy')
    case 'restart_storm':
      return t('notify.eventRestart')
    case 'recovery':
      return t('notify.eventRecovery')
    case 'host_cpu':
      return t('notify.eventHostCpu')
    case 'host_memory':
      return t('notify.eventHostMemory')
    case 'host_disk':
      return t('notify.eventHostDisk')
    case 'node_offline':
      return t('notify.eventNodeOffline')
    case 'host_recovery':
      return t('notify.eventHostRecovery')
    case 'node_online':
      return t('notify.eventNodeOnline')
    default:
      return eventType
  }
}

function eventTypeBadgeClass(eventType: string): string {
  switch (eventType) {
    case 'exit_nonzero':
    case 'node_offline':
      return 'bg-red-500/10 text-red-600 dark:text-red-400 border-red-500/20'
    case 'unhealthy':
    case 'host_disk':
      return 'bg-amber-500/10 text-amber-600 dark:text-amber-400 border-amber-500/20'
    case 'restart_storm':
    case 'host_cpu':
    case 'host_memory':
      return 'bg-orange-500/10 text-orange-600 dark:text-orange-400 border-orange-500/20'
    case 'recovery':
    case 'host_recovery':
    case 'node_online':
      return 'bg-emerald-500/10 text-emerald-600 dark:text-emerald-400 border-emerald-500/20'
    default:
      return ''
  }
}

function formatAlertTime(raw: string): string {
  if (!raw) return '-'
  const d = new Date(raw)
  if (Number.isNaN(d.getTime())) return raw
  const pad = (n: number) => String(n).padStart(2, '0')
  return `${d.getFullYear()}-${pad(d.getMonth() + 1)}-${pad(d.getDate())} ${pad(d.getHours())}:${pad(d.getMinutes())}:${pad(d.getSeconds())}`
}

onMounted(loadHistory)
onUnmounted(cancelPreparation)
</script>

<template>
  <!-- Alert History -->
  <Card>
    <CardHeader class="flex flex-row flex-wrap items-start justify-between gap-3">
      <div class="flex items-start gap-3">
        <div class="size-8 rounded-lg bg-muted flex items-center justify-center shrink-0 mt-0.5">
          <History class="size-4 text-muted-foreground" />
        </div>
        <div>
          <CardTitle class="text-base">{{ t('notify.historyTitle') }}</CardTitle>
          <CardDescription class="mt-1">{{ t('notify.historyTip') }}</CardDescription>
        </div>
      </div>
      <div class="flex items-center gap-2 shrink-0">
        <Button variant="outline" size="sm" :disabled="historyLoading || clearingHistory" @click="loadHistory">
          <RefreshCw class="size-3.5" :class="{ 'animate-spin': historyLoading }" />
          {{ t('notify.historyRefresh') }}
        </Button>
        <Button
          v-if="alertHistory.length > 0"
          variant="outline"
          size="sm"
          class="text-destructive hover:text-destructive"
          :disabled="historyLoading || clearingHistory"
          @click="handleClearHistory"
        >
          <Trash2 class="size-3.5" />
          {{ t('notify.historyClear') }}
        </Button>
      </div>
    </CardHeader>
    <CardContent>
      <div
        v-if="!historyLoading && alertHistory.length === 0"
        class="rounded-lg border border-dashed py-8 text-center text-xs text-muted-foreground"
      >
        {{ t('notify.historyEmpty') }}
      </div>
      <div v-else class="space-y-2.5">
        <div
          v-for="item in alertHistory"
          :key="item.id"
          class="rounded-lg border p-3 text-xs space-y-1.5 bg-muted/20"
        >
          <div class="flex flex-wrap items-center justify-between gap-2">
            <div class="flex flex-wrap items-center gap-2 min-w-0">
              <Badge variant="outline" class="text-[11px]" :class="eventTypeBadgeClass(item.event_type)">
                {{ eventTypeLabel(item.event_type) }}
              </Badge>
              <Badge
                variant="outline"
                class="text-[11px]"
                :class="item.status === 'sent'
                  ? 'bg-emerald-500/10 text-emerald-600 dark:text-emerald-400 border-emerald-500/20'
                  : 'bg-red-500/10 text-red-600 dark:text-red-400 border-red-500/20'"
              >
                {{ item.status === 'sent' ? t('notify.statusSent') : t('notify.statusFailed') }}
              </Badge>
              <span class="font-medium text-foreground truncate">{{ item.title }}</span>
            </div>
            <span class="font-mono text-[11px] text-muted-foreground tabular-nums shrink-0">
              {{ formatAlertTime(item.created_at) }}
            </span>
          </div>
          <template v-if="isHostOrNodeAlert(item.event_type)">
            <Badge v-if="item.node_name || item.node_id" variant="secondary" class="max-w-full font-mono break-all whitespace-normal">
              {{ item.node_name || item.node_id }}
            </Badge>
          </template>
          <div v-else-if="item.node_name || item.node_id || item.container_name || item.container_id" class="flex flex-wrap items-center gap-x-3 gap-y-1 text-muted-foreground">
            <span v-if="item.node_name || item.node_id || item.container_name" class="font-mono break-all">
              {{ [item.node_name || item.node_id, item.container_name].filter(Boolean).join(' / ') }}
            </span>
            <span v-if="item.container_id" class="font-mono break-all opacity-75">({{ item.container_id }})</span>
          </div>
          <p v-if="item.error_message" class="text-destructive break-words text-[11px]">
            {{ item.error_message }}
          </p>
          <div v-if="!isHostOrNodeAlert(item.event_type) && (item.container_id || item.container_name)" class="flex flex-wrap gap-2 pt-1">
            <Button v-for="action in (['locate', 'logs'] as const)" :key="action" variant="outline" size="sm" as-child>
              <RouterLink :to="containerLocation(item.node_id || '', item.container_id, item.container_name, action)">
                {{ t(action === 'locate' ? 'notify.locateContainer' : 'notify.viewContainerLogs') }}
              </RouterLink>
            </Button>
            <Button
              variant="outline"
              size="sm"
              data-testid="diagnose-alert"
              :disabled="agentStore.isBusy"
              @click="diagnoseAlert(item)"
            >
              <Sparkles class="size-3.5" />
              {{ t('agent.diagnose') }}
            </Button>
          </div>
        </div>
      </div>
    </CardContent>
  </Card>
</template>
