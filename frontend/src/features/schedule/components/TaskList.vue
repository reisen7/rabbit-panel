<script setup lang="ts">
import { computed, ref } from 'vue'
import { CalendarClock, History, Pencil, Play, Search, Trash2 } from 'lucide-vue-next'
import { Button } from '@/components/ui/button'
import { Switch } from '@/components/ui/switch'
import { Input } from '@/components/ui/input'
import { useI18n } from '@/composables/useI18n'
import { formatTime, statusColor } from '../timing'
import type { Task } from '../types'

const props = defineProps<{ tasks: Task[]; loading: boolean; saving: boolean; loadFailed: boolean; checks?: boolean }>()
const emit = defineEmits<{
  edit: [task: Task]
  history: [task: Task]
  toggle: [task: Task]
  confirm: [task: Task, operation: 'run' | 'remove']
}>()
const { t, language } = useI18n()
const query = ref('')
const filtered = computed(() => {
  const key = query.value.trim().toLowerCase()
  return props.tasks.filter(item => [item.name, item.containerName, item.containerId].some(s => s.toLowerCase().includes(key)))
})
const enabledCount = computed(() => props.tasks.filter(item => item.enabled).length)
const emptyTitle = computed(() => {
  if (props.loadFailed) return 'schedule.failedLoad'
  if (props.loading) return 'common.loading'
  if (props.tasks.length) return 'schedule.noMatch'
  return props.checks ? 'schedule.noChecks' : 'schedule.empty'
})
</script>

<template>
  <div class="min-w-0 space-y-3">
    <div v-if="tasks.length" class="flex flex-wrap items-center justify-between gap-3">
      <div class="relative w-full sm:w-72">
        <Search class="absolute left-3 top-1/2 -translate-y-1/2 size-4 text-muted-foreground" />
        <Input v-model="query" class="pl-9 bg-background" :placeholder="t('schedule.search')" :aria-label="t('schedule.search')" />
      </div>
      <span class="text-sm text-muted-foreground">{{ t('schedule.count', { total: tasks.length, enabled: enabledCount }) }}</span>
    </div>

    <div class="rounded-xl border bg-card shadow-2xs divide-y">
      <div v-if="loadFailed || !filtered.length" class="flex flex-col items-center gap-2 px-6 py-16 text-center">
        <CalendarClock class="size-10 text-muted-foreground mb-2" />
        <h3 class="font-medium">{{ t(emptyTitle) }}</h3>
        <p v-if="!loading && !tasks.length && !loadFailed" class="text-sm text-muted-foreground">{{ t(checks ? 'schedule.checksHint' : 'schedule.emptyHint') }}</p>
      </div>
      <template v-else>
        <article v-for="task in filtered" :key="task.id" class="grid min-w-0 gap-4 p-4 sm:grid-cols-2"
          :class="{ 'xl:grid-cols-[1.3fr_1fr_1fr_auto] xl:items-center': !checks }">
          <div class="min-w-0 space-y-1.5">
            <h3 class="font-semibold break-all">{{ task.name }}</h3>
            <p class="text-sm break-all">{{ t('schedule.' + task.action) }} · {{ task.containerName }}</p>
            <code class="block text-xs text-muted-foreground">{{ task.containerId.slice(0, 12) }}</code>
          </div>
          <div class="space-y-1 text-sm">
            <p class="text-xs text-muted-foreground">{{ t('schedule.next') }}</p>
            <p class="font-medium tabular-nums">{{ task.enabled ? formatTime(task.nextAt, task.timezone, language) : t('schedule.paused') }}</p>
            <p class="text-xs text-muted-foreground break-words"><code>{{ task.cron }}</code> · {{ task.timezone }}</p>
          </div>
          <div class="space-y-1 text-sm">
            <p class="text-xs text-muted-foreground">{{ t('schedule.last') }}</p>
            <p class="font-medium" :class="statusColor(task.lastStatus)">{{ t('schedule.' + (task.lastStatus || 'never')) }}</p>
            <p class="tabular-nums text-xs text-muted-foreground">{{ formatTime(task.lastAt, task.timezone, language) }}</p>
          </div>
          <div class="flex flex-wrap items-center gap-1 sm:justify-end">
            <Switch :model-value="task.enabled" :disabled="saving || loading || task.lastStatus === 'running'"
              :aria-label="t('schedule.enabled') + ' ' + task.name" class="mr-2"
              @update:model-value="emit('toggle', task)" />
            <Button size="sm" variant="outline" :disabled="saving || loading || task.lastStatus === 'running'" @click="emit('confirm', task, 'run')">
              <Play />{{ t('schedule.run') }}
            </Button>
            <Button size="icon-sm" variant="ghost" :title="t('schedule.history')" :aria-label="t('schedule.history')" @click="emit('history', task)"><History /></Button>
            <Button size="icon-sm" variant="ghost" :title="t('common.edit')" :aria-label="t('common.edit')"
              :disabled="saving || loading || task.lastStatus === 'running'" @click="emit('edit', task)"><Pencil /></Button>
            <Button size="icon-sm" variant="ghost" class="text-destructive" :title="t('common.delete')" :aria-label="t('common.delete')"
              :disabled="saving || loading || task.lastStatus === 'running'" @click="emit('confirm', task, 'remove')"><Trash2 /></Button>
          </div>
        </article>
      </template>
    </div>
  </div>
</template>
