<script setup lang="ts">
import { computed } from 'vue'
import { Loader2, Play, RotateCw, Square, Trash2, X } from 'lucide-vue-next'
import { useI18n } from '@/composables/useI18n'
import type { BatchAction, BatchNodeSummary } from '../batch'
import type { BatchPhase } from '../store'
import { Badge } from '@/components/ui/badge'
import { Button } from '@/components/ui/button'

const { t } = useI18n()

const props = defineProps<{
  selectedCount: number
  nodeSummaries: readonly BatchNodeSummary[]
  phase: BatchPhase
  activeAction: BatchAction | null
  progress: { done: number; total: number }
  hasDetails: boolean
}>()

const emit = defineEmits<{
  action: [action: BatchAction]
  clear: []
  openDetails: []
}>()

const busy = computed(() => props.phase !== 'idle')
const nodeTitle = computed(() =>
  props.nodeSummaries.map((item) => `${item.displayName}: ${item.count}`).join(', '),
)

function actionLabel(action: BatchAction | null): string {
  switch (action) {
    case 'start':
      return t('container.start')
    case 'stop':
      return t('container.stop')
    case 'restart':
      return t('container.restart')
    case 'remove':
      return t('common.delete')
    default:
      return ''
  }
}
</script>

<template>
  <div
    v-if="selectedCount > 0 || busy || hasDetails"
    class="sticky top-2 z-20 flex flex-wrap items-center justify-between gap-2.5 rounded-lg border bg-card/95 px-3.5 py-2.5 shadow-sm backdrop-blur supports-[backdrop-filter]:bg-card/85"
    data-testid="container-batch-bar"
  >
    <div class="flex flex-wrap items-center gap-2 min-w-0 text-sm" aria-live="polite">
      <template v-if="busy">
        <Loader2 class="size-4 shrink-0 animate-spin text-primary" />
        <span v-if="phase === 'checking' || phase === 'confirming'" class="font-medium">
          {{ t('container.batch.checking') }}
        </span>
        <span v-else class="font-medium tabular-nums">
          {{ actionLabel(activeAction) }} ·
          {{ t('container.batch.progress', { done: progress.done, total: progress.total }) }}
        </span>
      </template>
      <template v-else-if="selectedCount > 0">
        <Badge variant="secondary" class="font-medium tabular-nums">
          {{ t('container.batch.selected', { count: selectedCount }) }}
        </Badge>
        <span
          v-if="nodeSummaries.length > 1"
          class="text-xs text-muted-foreground truncate max-w-[260px]"
          :title="nodeTitle"
        >
          {{ t('container.batch.nodes', { count: nodeSummaries.length }) }}
        </span>
      </template>
      <Button
        v-if="hasDetails && !busy"
        type="button"
        variant="link"
        size="sm"
        class="h-auto p-0 text-xs"
        data-testid="batch-open-details"
        @click="emit('openDetails')"
      >
        {{ t('container.batch.details') }}
      </Button>
    </div>

    <div class="flex flex-wrap items-center gap-1.5">
      <template v-if="selectedCount > 0">
        <Button
          type="button"
          size="sm"
          variant="outline"
          class="text-emerald-600 dark:text-emerald-400"
          :disabled="busy"
          data-testid="batch-start"
          @click="emit('action', 'start')"
        >
          <Play class="size-3.5" />
          {{ t('container.start') }}
        </Button>
        <Button
          type="button"
          size="sm"
          variant="outline"
          class="text-amber-600 dark:text-amber-400"
          :disabled="busy"
          data-testid="batch-stop"
          @click="emit('action', 'stop')"
        >
          <Square class="size-3.5" />
          {{ t('container.stop') }}
        </Button>
        <Button
          type="button"
          size="sm"
          variant="outline"
          :disabled="busy"
          data-testid="batch-restart"
          @click="emit('action', 'restart')"
        >
          <RotateCw class="size-3.5" />
          {{ t('container.restart') }}
        </Button>
        <Button
          type="button"
          size="sm"
          variant="outline"
          class="text-destructive hover:text-destructive"
          :disabled="busy"
          data-testid="batch-remove"
          @click="emit('action', 'remove')"
        >
          <Trash2 class="size-3.5" />
          {{ t('common.delete') }}
        </Button>
        <Button
          type="button"
          size="sm"
          variant="ghost"
          :disabled="busy"
          data-testid="batch-clear"
          @click="emit('clear')"
        >
          <X class="size-3.5" />
          {{ t('container.batch.clear') }}
        </Button>
      </template>
    </div>
  </div>
</template>
