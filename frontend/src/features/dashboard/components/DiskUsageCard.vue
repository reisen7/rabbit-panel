<script setup lang="ts">
import { computed, onMounted, onUnmounted, ref, watch } from 'vue'
import { useRouter } from 'vue-router'
import { AlertTriangle, ArrowRight, Eraser, HardDrive, Loader2, RefreshCw, Trash2 } from 'lucide-vue-next'
import { useI18n } from '@/composables/useI18n'
import { useConfirm } from '@/composables/useConfirm'
import { useToast } from '@/composables/useToast'
import { useNodesStore } from '@/features/node/store'
import { getTargetNodeId } from '@/features/node/targetNode'
import { formatBytes } from '@/utils/format'
import { diskUsageApi, type DiskUsageCategory, type DiskUsageSummary } from '../api'
import { Badge } from '@/components/ui/badge'
import { Button } from '@/components/ui/button'
import { Card, CardContent, CardDescription, CardHeader, CardTitle } from '@/components/ui/card'
import { Progress } from '@/components/ui/progress'

type CategoryKey = 'images' | 'containers' | 'volumes' | 'buildCache'

interface DiskCategoryView {
  key: CategoryKey
  label: string
  category: DiskUsageCategory
  share: number
  indicatorClass: string
  route: string | null
}

const { t } = useI18n()
const router = useRouter()
const { confirm } = useConfirm()
const toast = useToast()
const nodesStore = useNodesStore()

const summary = ref<DiskUsageSummary | null>(null)
const loading = ref(false)
const failed = ref(false)
const pruningMode = ref<'dangling' | 'all' | null>(null)
const pruning = computed(() => pruningMode.value !== null)

let controller: AbortController | null = null
let requestSeq = 0

const EMPTY_CATEGORY: DiskUsageCategory = {
  count: 0,
  activeCount: 0,
  totalSize: 0,
  reclaimableSize: 0,
}

const categories = computed<DiskCategoryView[]>(() => {
  const data = summary.value
  const total = data?.totalSize ?? 0
  const entries: Array<Omit<DiskCategoryView, 'share'>> = [
    {
      key: 'images',
      label: t('dashboard.diskUsage.images'),
      category: data?.images ?? EMPTY_CATEGORY,
      indicatorClass: 'bg-blue-500',
      route: '/images',
    },
    {
      key: 'containers',
      label: t('dashboard.diskUsage.containers'),
      category: data?.containers ?? EMPTY_CATEGORY,
      indicatorClass: 'bg-emerald-500',
      route: '/containers',
    },
    {
      key: 'volumes',
      label: t('dashboard.diskUsage.volumes'),
      category: data?.volumes ?? EMPTY_CATEGORY,
      indicatorClass: 'bg-amber-500',
      route: '/volumes',
    },
    {
      key: 'buildCache',
      label: t('dashboard.diskUsage.buildCache'),
      category: data?.buildCache ?? EMPTY_CATEGORY,
      indicatorClass: 'bg-violet-500',
      route: null,
    },
  ]
  return entries.map((entry) => ({
    ...entry,
    share: total > 0 ? Math.min(100, Math.max(0, (entry.category.totalSize / total) * 100)) : 0,
  }))
})

function openManage(route: string | null) {
  if (route) void router.push(route)
}

async function loadUsage() {
  controller?.abort()
  const next = new AbortController()
  controller = next
  const seq = ++requestSeq
  loading.value = true
  failed.value = false
  try {
    const data = await diskUsageApi.get(next.signal)
    if (seq !== requestSeq) return
    summary.value = data
  } catch {
    if (seq !== requestSeq || next.signal.aborted) return
    failed.value = true
  } finally {
    if (seq === requestSeq) loading.value = false
  }
}

function isSuppressedPruneError(error: unknown): boolean {
  const candidate = error as {
    response?: { status?: number }
    code?: string
    name?: string
  } | null
  if (candidate?.response?.status === 401) return true
  return candidate?.code === 'ERR_CANCELED'
    || candidate?.name === 'CanceledError'
    || candidate?.name === 'AbortError'
}

function shouldSuggestPruningAll(all: boolean, report: { cachesDeleted: unknown[]; spaceReclaimed: number }): boolean {
  if (all) return false
  if (report.cachesDeleted.length !== 0 || report.spaceReclaimed !== 0) return false
  return (summary.value?.buildCache.reclaimableSize ?? 0) > 0
}

async function pruneBuildCache(all: boolean) {
  if (pruning.value) return
  const targetNode = getTargetNodeId()
  const confirmed = await confirm({
    description: t(all ? 'dashboard.diskUsage.pruneAllConfirm' : 'dashboard.diskUsage.pruneConfirm'),
    destructive: true,
  })
  if (!confirmed || getTargetNodeId() !== targetNode) return

  pruningMode.value = all ? 'all' : 'dangling'
  try {
    const report = await diskUsageApi.pruneBuildCache(all, targetNode)
    if (shouldSuggestPruningAll(all, report)) {
      toast.info(t('dashboard.diskUsage.pruneEmptyUseAll', {
        size: formatBytes(summary.value?.buildCache.reclaimableSize ?? 0),
      }))
    } else if (report.cachesDeleted.length === 0 && report.spaceReclaimed === 0) {
      toast.info(t('dashboard.diskUsage.pruneEmpty'))
    } else {
      toast.success(t('dashboard.diskUsage.pruneSuccess', {
        count: report.cachesDeleted.length,
        size: formatBytes(report.spaceReclaimed),
      }))
    }
    if (getTargetNodeId() === targetNode) {
      await loadUsage()
    }
  } catch (error) {
    if (!isSuppressedPruneError(error)) {
      toast.error(t('dashboard.diskUsage.pruneFailed'))
    }
  } finally {
    pruningMode.value = null
  }
}

watch(() => nodesStore.currentNodeId, () => {
  controller?.abort()
  summary.value = null
  failed.value = false
  void loadUsage()
})

onMounted(() => {
  void loadUsage()
})

onUnmounted(() => {
  controller?.abort()
})
</script>

<template>
  <Card data-testid="disk-usage-card">
    <CardHeader class="flex flex-row flex-wrap items-start justify-between gap-2 pb-3">
      <div class="space-y-1 min-w-0">
        <CardTitle class="text-base flex items-center gap-2">
          <HardDrive class="size-4 text-primary shrink-0" />
          <span class="truncate">{{ t('dashboard.diskUsage.title') }}</span>
        </CardTitle>
        <CardDescription class="text-xs">
          {{ t('dashboard.diskUsage.subtitle') }}
        </CardDescription>
      </div>

      <div class="flex flex-wrap items-center gap-1.5 shrink-0">
        <Badge v-if="summary" variant="secondary" class="tabular-nums" data-testid="disk-usage-total">
          {{ t('dashboard.diskUsage.total') }}: {{ formatBytes(summary.totalSize) }}
        </Badge>
        <Badge v-if="summary" variant="warning" class="tabular-nums" data-testid="disk-usage-reclaimable">
          {{ t('dashboard.diskUsage.reclaimable') }}: {{ formatBytes(summary.reclaimableSize) }}
        </Badge>
        <Button
          type="button"
          variant="outline"
          size="sm"
          :disabled="loading"
          data-testid="disk-usage-refresh"
          @click="loadUsage()"
        >
          <RefreshCw class="size-3.5" :class="{ 'animate-spin': loading }" />
          {{ t('common.refresh') }}
        </Button>
      </div>
    </CardHeader>

    <CardContent class="space-y-3">
      <div
        v-if="failed"
        class="flex flex-wrap items-center justify-between gap-2 rounded-md border border-destructive/30 bg-destructive/10 px-3 py-2 text-xs text-destructive"
        data-testid="disk-usage-error"
      >
        <span class="flex items-center gap-2">
          <AlertTriangle class="size-3.5 shrink-0" />
          {{ t('dashboard.diskUsage.loadFailed') }}
        </span>
        <Button
          type="button"
          variant="outline"
          size="sm"
          class="h-7 px-2 text-xs"
          :disabled="loading"
          data-testid="disk-usage-retry"
          @click="loadUsage()"
        >
          <RefreshCw class="size-3" :class="{ 'animate-spin': loading }" />
          {{ t('common.refresh') }}
        </Button>
      </div>

      <div
        v-if="!summary && !failed"
        class="rounded-md border border-dashed py-8 text-center text-xs text-muted-foreground"
      >
        {{ loading ? t('common.loading') : t('dashboard.diskUsage.loadFailed') }}
      </div>

      <div
        v-if="summary"
        class="grid grid-cols-1 sm:grid-cols-2 xl:grid-cols-4 gap-3"
      >
        <div
          v-for="item in categories"
          :key="item.key"
          class="rounded-lg border bg-muted/20 p-3 flex flex-col gap-2.5"
          :data-testid="`disk-category-${item.key}`"
        >
          <div class="space-y-0.5">
            <div class="text-xs font-medium text-muted-foreground">{{ item.label }}</div>
            <div class="text-lg font-semibold tracking-tight tabular-nums">
              {{ formatBytes(item.category.totalSize) }}
            </div>
          </div>

          <div class="space-y-1.5 text-[11px] text-muted-foreground">
            <div>{{ t('dashboard.diskUsage.activeOfTotal', { active: item.category.activeCount, total: item.category.count }) }}</div>
            <div class="tabular-nums">{{ t('dashboard.diskUsage.reclaimable') }}: {{ formatBytes(item.category.reclaimableSize) }}</div>
            <Progress :model-value="item.share" class="h-1.5" :indicator-class="item.indicatorClass" />
          </div>

          <div v-if="item.key === 'buildCache'" class="mt-auto flex flex-wrap items-center gap-1.5">
            <Button
              type="button"
              variant="secondary"
              size="sm"
              class="h-8 px-2.5 text-xs font-medium border border-amber-500/40 bg-amber-500/15 text-amber-700 hover:bg-amber-500/25 dark:text-amber-300"
              :disabled="pruning"
              data-testid="prune-build-cache"
              @click="pruneBuildCache(false)"
            >
              <Loader2 v-if="pruningMode === 'dangling'" class="size-3.5 animate-spin" />
              <Trash2 v-else class="size-3.5" />
              {{ t('dashboard.diskUsage.pruneBuildCache') }}
            </Button>
            <Button
              type="button"
              variant="outline"
              size="sm"
              class="h-8 px-2.5 text-xs font-medium border-destructive/50 bg-destructive/15 text-destructive hover:bg-destructive/25"
              :disabled="pruning"
              data-testid="prune-all-build-cache"
              @click="pruneBuildCache(true)"
            >
              <Loader2 v-if="pruningMode === 'all'" class="size-3.5 animate-spin" />
              <Eraser v-else class="size-3.5" />
              {{ t('dashboard.diskUsage.pruneAllBuildCache') }}
            </Button>
          </div>
          <div v-else class="mt-auto">
            <Button
              type="button"
              variant="outline"
              size="sm"
              class="h-7 px-2.5 text-xs"
              :data-testid="`disk-manage-${item.key}`"
              @click="openManage(item.route)"
            >
              {{ t('dashboard.diskUsage.manage') }}
              <ArrowRight class="size-3.5" />
            </Button>
          </div>
        </div>
      </div>
    </CardContent>
  </Card>
</template>
