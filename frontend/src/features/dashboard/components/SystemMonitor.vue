<script setup lang="ts">
import { onMounted, onUnmounted } from 'vue'
import { useSystemStore } from '../store'
import { useI18n } from '@/composables/useI18n'
import StatsNotice from './StatsNotice.vue'
import { Progress } from '@/components/ui/progress'

const systemStore = useSystemStore()
const { t } = useI18n()

onMounted(() => {
  systemStore.startPolling()
})

onUnmounted(() => {
  systemStore.stopPolling()
})

function getProgressClass(percent: number): string {
  if (percent >= 90) return 'bg-destructive'
  if (percent >= 70) return 'bg-amber-500'
  return 'bg-emerald-500'
}
</script>

<template>
  <div class="hidden md:flex items-center gap-3 xl:gap-4 2xl:gap-5 shrink-0">
    <StatsNotice />
    <!-- CPU -->
    <div class="flex items-center gap-1.5 shrink-0">
      <span class="text-xs text-muted-foreground whitespace-nowrap">{{ t('system.cpu') }}</span>
      <Progress
        :model-value="systemStore.stats.cpu"
        class="hidden xl:block h-1.5 w-14 2xl:w-16"
        :indicator-class="getProgressClass(systemStore.stats.cpu)"
      />
      <span class="text-xs font-medium tabular-nums text-foreground min-w-[38px] text-right whitespace-nowrap">
        {{ systemStore.hasStats ? systemStore.stats.cpu.toFixed(1) + '%' : '--' }}
      </span>
    </div>

    <!-- Memory -->
    <div class="flex items-center gap-1.5 shrink-0">
      <span class="text-xs text-muted-foreground whitespace-nowrap">{{ t('system.memory') }}</span>
      <Progress
        :model-value="systemStore.stats.memory"
        class="hidden xl:block h-1.5 w-14 2xl:w-16"
        :indicator-class="getProgressClass(systemStore.stats.memory)"
      />
      <span class="text-xs font-medium tabular-nums text-foreground min-w-[38px] text-right whitespace-nowrap">
        {{ systemStore.hasStats ? systemStore.stats.memory.toFixed(1) + '%' : '--' }}
      </span>
    </div>

    <!-- Disk -->
    <div class="flex items-center gap-1.5 shrink-0">
      <span class="text-xs text-muted-foreground whitespace-nowrap">{{ t('system.disk') }}</span>
      <Progress
        :model-value="systemStore.stats.disk"
        class="hidden xl:block h-1.5 w-14 2xl:w-16"
        :indicator-class="getProgressClass(systemStore.stats.disk)"
      />
      <span class="text-xs font-medium tabular-nums text-foreground min-w-[38px] text-right whitespace-nowrap">
        {{ systemStore.hasStats ? systemStore.stats.disk.toFixed(1) + '%' : '--' }}
      </span>
    </div>

    <!-- Server Time (shown only on 2xl wide screens, never wraps) -->
    <div v-if="!systemStore.error" class="hidden 2xl:flex items-center gap-1.5 pl-3 border-l border-border shrink-0 whitespace-nowrap">
      <span class="text-xs text-muted-foreground whitespace-nowrap">{{ t('system.serverTime') }}</span>
      <span class="text-xs font-medium font-mono tabular-nums text-foreground whitespace-nowrap">
        {{ systemStore.stats.time || '--:--:--' }}
      </span>
    </div>
  </div>
</template>
