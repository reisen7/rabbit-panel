<script setup lang="ts">
import { computed, onMounted, onUnmounted, ref, watch } from 'vue'
import { RouterLink } from 'vue-router'
import { Activity, Cpu, ExternalLink, MemoryStick, RefreshCw } from 'lucide-vue-next'
import { useI18n } from '@/composables/useI18n'
import { getTargetNodeId } from '@/features/node/targetNode'
import { containerLocation } from '@/features/container/location'
import { formatBytes } from '@/utils/format'
import {
  insightsApi,
  sortTopContainers,
  type TopContainerStat,
  type TopMetric,
} from '../api'
import { Button } from '@/components/ui/button'
import { Card, CardContent, CardDescription, CardHeader, CardTitle } from '@/components/ui/card'
import { Progress } from '@/components/ui/progress'

const { t } = useI18n()

const metric = ref<TopMetric>('cpu')
const loading = ref(false)
const failed = ref(false)
const items = ref<TopContainerStat[]>([])
const totalRunning = ref(0)

let controller: AbortController | null = null
let requestSeq = 0

const topItems = computed(() => sortTopContainers(items.value, metric.value, 5))

function barPercent(item: TopContainerStat): number {
  if (metric.value === 'cpu') {
    return Math.min(100, Math.max(0, item.cpu_percent))
  }
  if (item.memory_percent > 0) {
    return Math.min(100, Math.max(0, item.memory_percent))
  }
  const maxMem = Math.max(...topItems.value.map((x) => x.memory_usage), 1)
  return Math.min(100, Math.max(0, (item.memory_usage / maxMem) * 100))
}

function metricValueText(item: TopContainerStat): string {
  if (metric.value === 'cpu') {
    return `${item.cpu_percent.toFixed(1)}%`
  }
  if (item.has_memory_limit && item.memory_limit > 0) {
    return `${formatBytes(item.memory_usage)} / ${formatBytes(item.memory_limit)}`
  }
  return formatBytes(item.memory_usage)
}

async function loadTop(refresh = false) {
  controller?.abort()
  const next = new AbortController()
  controller = next
  const seq = ++requestSeq
  loading.value = true
  failed.value = false
  try {
    const resp = await insightsApi.topContainers(refresh, next.signal)
    if (seq !== requestSeq) return
    items.value = resp.items
    totalRunning.value = resp.total_running
  } catch {
    if (seq !== requestSeq || next.signal.aborted) return
    failed.value = true
  } finally {
    if (seq === requestSeq) loading.value = false
  }
}

watch(getTargetNodeId, () => {
  items.value = []
  totalRunning.value = 0
  void loadTop(false)
})

onMounted(() => {
  void loadTop(false)
})

onUnmounted(() => {
  controller?.abort()
})
</script>

<template>
  <Card data-testid="top-containers-card">
    <CardHeader class="flex flex-row flex-wrap items-start justify-between gap-2 pb-3">
      <div class="space-y-1 min-w-0">
        <CardTitle class="text-base flex items-center gap-2">
          <Activity class="size-4 text-primary shrink-0" />
          <span class="truncate">{{ t('insights.topTitle') }}</span>
        </CardTitle>
        <CardDescription class="text-xs">
          {{ t('insights.topSubtitle', { running: totalRunning }) }}
        </CardDescription>
      </div>

      <div class="flex items-center gap-1.5 shrink-0">
        <div class="inline-flex rounded-md border p-0.5 bg-muted/40">
          <Button
            type="button"
            size="sm"
            class="h-6 px-2 text-xs"
            :variant="metric === 'cpu' ? 'secondary' : 'ghost'"
            data-testid="top-metric-cpu"
            @click="metric = 'cpu'"
          >
            <Cpu class="size-3" />
            CPU
          </Button>
          <Button
            type="button"
            size="sm"
            class="h-6 px-2 text-xs"
            :variant="metric === 'memory' ? 'secondary' : 'ghost'"
            data-testid="top-metric-memory"
            @click="metric = 'memory'"
          >
            <MemoryStick class="size-3" />
            {{ t('system.memory') }}
          </Button>
        </div>

        <Button
          type="button"
          variant="outline"
          size="icon-sm"
          :disabled="loading"
          :title="t('common.refresh')"
          data-testid="top-refresh"
          @click="loadTop(true)"
        >
          <RefreshCw class="size-3.5" :class="{ 'animate-spin': loading }" />
        </Button>
      </div>
    </CardHeader>

    <CardContent>
      <div v-if="failed" class="rounded-md border border-dashed py-8 text-center text-xs text-muted-foreground">
        {{ t('insights.topFailed') }}
      </div>
      <div v-else-if="!loading && topItems.length === 0" class="rounded-md border border-dashed py-8 text-center text-xs text-muted-foreground">
        {{ t('insights.topEmpty') }}
      </div>
      <div v-else class="space-y-3">
        <div
          v-for="(item, idx) in topItems"
          :key="item.id"
          class="space-y-1.5 rounded-md border bg-muted/20 p-2.5"
        >
          <div class="flex items-center justify-between gap-2 text-xs">
            <div class="flex items-center gap-2 min-w-0">
              <span class="font-mono text-[11px] text-muted-foreground w-4 shrink-0">#{{ idx + 1 }}</span>
              <RouterLink
                :to="containerLocation(getTargetNodeId(), item.id, item.name, 'logs')"
                class="font-medium truncate hover:underline inline-flex items-center gap-1 min-w-0"
                :title="`${item.name} (${item.image})`"
              >
                <span class="truncate">{{ item.name }}</span>
                <ExternalLink class="size-3 shrink-0 opacity-60" />
              </RouterLink>
            </div>
            <span class="font-mono tabular-nums font-medium shrink-0">{{ metricValueText(item) }}</span>
          </div>
          <Progress :model-value="barPercent(item)" class="h-1.5" />
        </div>
      </div>
    </CardContent>
  </Card>
</template>
