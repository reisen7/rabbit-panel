<script setup lang="ts">
import { computed, onMounted, onUnmounted, ref, watch } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import { Bell, Plus, RefreshCw } from 'lucide-vue-next'
import { useI18n } from '@/composables/useI18n'
import { useToast } from '@/composables/useToast'
import { useConfirm } from '@/composables/useConfirm'
import { useNodeRefresh } from '@/features/node/useNodeRefresh'
import { Button } from '@/components/ui/button'
import NotifySettings from '@/features/notify/NotifySettings.vue'
import TaskList from './components/TaskList.vue'
import { summarizeChecks } from './checks'
import { Dialog, DialogContent, DialogDescription, DialogHeader, DialogTitle } from '@/components/ui/dialog'
import TaskEditor from './components/TaskEditor.vue'
import { schedules } from './api'
import type { CheckBatch } from './batch'
import { formatTime, statusColor } from './timing'
import type { Task, TaskInput, Run } from './types'

const { t, language } = useI18n()
const { confirm } = useConfirm()
const toast = useToast()
const tasks = ref<Task[]>([])
const actions = computed(() => tasks.value.filter(task => task.action !== 'check'))
const checks = computed(() => tasks.value.filter(task => task.action === 'check'))
const today = computed(() => summarizeChecks(checks.value, new Date()))
const route = useRoute()
const router = useRouter()
const showNotify = ref(false)

// Old /settings/notify bookmarks redirect here. Consume the query so refresh won't reopen the dialog.
watch(() => route.query.notify, value => {
  if (value !== '1') return
  showNotify.value = true
  void router.replace({ query: { ...route.query, notify: undefined } })
}, { immediate: true })

const loading = ref(false)
const loadFailed = ref(false)
const saving = ref(false)
const confirming = ref(false)
type EditorTarget = Task | 'operation' | 'check'
const editor = ref<EditorTarget>()
const editing = computed(() => typeof editor.value === 'object' ? editor.value : undefined)
const batch = ref<CheckBatch>()
const history = ref<Task>()
const runs = ref<Run[]>([])
const historyLoading = ref(false)
let generation = 0
let timer: ReturnType<typeof setInterval> | undefined

async function refresh() {
  if (loading.value) return
  const version = generation
  loading.value = true
  try {
    const data = await schedules.list()
    if (generation !== version) return
    tasks.value = data
    loadFailed.value = false
  } catch {
    if (generation === version) loadFailed.value = true
  } finally {
    if (generation === version) loading.value = false
  }
}

async function loadHistory(task: Task) {
  history.value = task
  historyLoading.value = true
  const version = generation
  try {
    const data = await schedules.history(task.id)
    if (generation === version && history.value === task) runs.value = data
  } catch {
    if (generation === version && history.value === task) history.value = undefined
  } finally {
    if (generation === version && history.value === task) historyLoading.value = false
  }
}

function edit(target: EditorTarget) {
  batch.value = undefined
  editor.value = target
}

async function change(request: () => Promise<void | false>, message: string, params?: Record<string, number>) {
  if (saving.value || loading.value) return
  const version = generation
  saving.value = true
  try {
    const completed = await request()
    if (version !== generation || completed === false) return
    editor.value = undefined
    toast.success(t('schedule.' + message, params))
  } catch {
    // The shared request interceptor reports the server error. Keep editor input.
  } finally {
    if (version === generation) {
      saving.value = false
      await refresh()
    }
  }
}

function save(input: TaskInput) {
  return change(() => schedules.save(editing.value?.id, input), 'saved')
}

function createChecks(inputs: TaskInput[]) {
  if (editor.value !== 'check' || !inputs.length || inputs.some(input => input.action !== 'check')) return
  const version = generation
  return change(async () => {
    batch.value = {
      total: inputs.length, finished: 0, failed: 0, createdIds: batch.value?.createdIds ?? [],
    }
    const progress = batch.value
    // Use the single-task API on existing workers. Stop before dispatching to a different node.
    for (const input of inputs) {
      if (version !== generation) return false
      try {
        await schedules.save(undefined, input)
        progress.createdIds.push(input.containerId)
      } catch {
        progress.failed++
      }
      progress.finished++
    }
    if (progress.failed) return false
  }, 'batchCreated', { count: inputs.length })
}

async function confirmAction(task: Task, operation: 'run' | 'remove') {
  const version = generation
  confirming.value = true
  const ok = await confirm({
    title: t(operation === 'run' ? 'schedule.run' : 'common.delete'),
    description: t(operation === 'run' ? 'schedule.confirmRun' : 'schedule.confirmDelete', {
      name: task.name, container: task.containerName, action: t('schedule.' + task.action),
    }),
    destructive: operation === 'remove' || task.action === 'stop' || task.action === 'restart',
  })
  confirming.value = false
  if (!ok || generation !== version) return
  await change(() => schedules[operation](task), operation === 'run' ? 'accepted' : 'deleted')
}

useNodeRefresh(() => {
  // A worker may use the same numeric task IDs as the previous node.
  generation++
  editor.value = undefined
  batch.value = undefined
  history.value = undefined
  tasks.value = []
  runs.value = []
  showNotify.value = false
  saving.value = loading.value = loadFailed.value = false
  return refresh()
})

onMounted(() => {
  void refresh()
  timer = setInterval(() => {
    if (document.hidden || confirming.value || editor.value || saving.value || loadFailed.value) return
    if (!history.value) void refresh()
    else if (!historyLoading.value) void loadHistory(history.value)
  }, 10000)
})
onUnmounted(() => { generation++; clearInterval(timer) })
</script>

<template>
  <section class="space-y-5">
    <div class="flex flex-wrap items-center justify-between gap-3">
      <div>
        <h2 class="text-xl font-semibold tracking-tight">{{ t('sideNav.schedules') }}</h2>
        <p class="mt-1 text-sm text-muted-foreground">{{ t('schedule.hint') }}</p>
      </div>
      <div class="flex flex-wrap items-center gap-2">
        <Button variant="outline" data-testid="open-notifications" @click="showNotify = true">
          <Bell />{{ t('notify.title') }}
        </Button>
        <Button variant="outline" :disabled="loading || saving" @click="refresh">
          <RefreshCw :class="{ 'animate-spin': loading }" />{{ t('common.refresh') }}
        </Button>
        <Button data-testid="new-operation" :disabled="loading || saving || loadFailed" @click="edit('operation')"><Plus />{{ t('schedule.create') }}</Button>
      </div>
    </div>

    <TaskList :key="generation" :tasks="actions" :loading="loading" :saving="saving" :load-failed="loadFailed"
      @toggle="task => change(() => schedules.toggle(task), 'saved')" @confirm="confirmAction"
      @edit="edit" @history="task => { runs = []; loadHistory(task) }" />

    <NotifySettings v-if="showNotify" @close="showNotify = false">
      <template #checks>
        <div class="space-y-4">
          <div class="flex flex-wrap items-center justify-between gap-3">
            <p class="min-w-48 flex-1 text-sm text-muted-foreground">{{ t('schedule.checksIntro') }}</p>
            <div class="flex items-center gap-2">
              <Button size="icon-sm" variant="outline" :aria-label="t('common.refresh')" :disabled="loading || saving" @click="refresh">
                <RefreshCw :class="{ 'animate-spin': loading }" />
              </Button>
              <Button size="sm" data-testid="new-check" :disabled="loading || saving || loadFailed" @click="edit('check')">
                <Plus />{{ t('schedule.createCheck') }}
              </Button>
            </div>
          </div>
          <div v-if="checks.length && !loadFailed" class="space-y-2 rounded-lg border bg-muted/30 p-3">
            <div class="flex flex-wrap items-baseline justify-between gap-1">
              <h3 class="text-sm font-medium">{{ t('schedule.report') }}</h3>
              <span class="text-xs text-muted-foreground">{{ t('schedule.reportHint') }}</span>
            </div>
            <div class="grid grid-cols-2 gap-2 text-xs sm:grid-cols-4">
              <span v-for="(count, status) in today" :key="status" class="flex items-center justify-between rounded-md bg-background px-3 py-2">
                {{ t('schedule.' + status) }}
                <strong class="text-base tabular-nums" :class="status === 'pending' ? 'text-muted-foreground' : statusColor(status)">{{ count }}</strong>
              </span>
            </div>
          </div>
          <TaskList checks :tasks="checks" :loading="loading" :saving="saving" :load-failed="loadFailed"
            @toggle="task => change(() => schedules.toggle(task), 'saved')" @confirm="confirmAction"
            @edit="edit" @history="task => { runs = []; loadHistory(task) }" />
        </div>
      </template>
    </NotifySettings>

    <TaskEditor v-if="editor" :task="editing" :inspection="editor === 'check'" :saving="saving || loading" :batch="batch"
      @close="editor = undefined" @save="save" @create-checks="createChecks" />
    <Dialog :open="!!history" @update:open="open => { if (!open) { history = undefined; refresh() } }">
      <DialogContent v-if="history" class="sm:max-w-xl max-h-[85dvh] overflow-y-auto">
        <DialogHeader>
          <DialogTitle class="break-all pr-8">{{ t('schedule.history') }} · {{ history.name }}</DialogTitle>
          <DialogDescription>{{ t('schedule.recent') }} · {{ history.timezone }}</DialogDescription>
        </DialogHeader>
        <p v-if="!runs.length" class="py-8 text-center text-muted-foreground">{{ t(historyLoading ? 'common.loading' : 'schedule.never') }}</p>
        <div v-else class="divide-y">
          <div v-for="run in runs" :key="run.id" class="space-y-1.5 py-3 text-sm">
            <div class="flex justify-between gap-2">
              <span class="tabular-nums">{{ formatTime(run.startedAt, history.timezone, language) }}</span>
              <strong :class="statusColor(run.status)">{{ t('schedule.' + run.status) }}</strong>
            </div>
            <p class="text-muted-foreground break-all">{{ t('schedule.' + run.trigger) }} · {{ t('schedule.' + run.action) }} · {{ run.containerName }}</p>
            <p v-if="run.message" class="break-all">{{ run.status === 'skipped' ? t('schedule.' + run.message) : run.message }}</p>
          </div>
        </div>
      </DialogContent>
    </Dialog>
  </section>
</template>
