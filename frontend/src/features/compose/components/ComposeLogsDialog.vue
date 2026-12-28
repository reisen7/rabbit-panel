<script setup lang="ts">
import { ref, computed, watch, nextTick, onUnmounted } from 'vue'
import {
  AlertTriangle,
  CheckCircle2,
  Download,
  Loader2,
  Maximize2,
  Minimize2,
  Search,
  Sparkles,
  Trash2,
  XCircle,
} from 'lucide-vue-next'
import { useI18n } from '@/composables/useI18n'
import { useToast } from '@/composables/useToast'
import { renderLogLine } from '@/utils/logHighlight'
import { getTargetNodeId } from '@/features/node/targetNode'
import { useAgentStore } from '@/features/agent/store'
import { useDiagnosis } from '@/features/agent/useDiagnosis'
import { redactDiagnosticText } from '@/features/agent/diagnosis'
import { composeApi } from '../api'
import {
  buildLogFilename,
  buildLogText,
  countLogLevels,
  filterLogEntries,
  makeLogEntry,
  type LogEntry,
  type LogFilter,
} from '@/features/container/logs'
import { Button } from '@/components/ui/button'
import { Checkbox } from '@/components/ui/checkbox'
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from '@/components/ui/dialog'
import { Input } from '@/components/ui/input'
import { Label } from '@/components/ui/label'
import {
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from '@/components/ui/select'
import { Switch } from '@/components/ui/switch'

const ALL_SERVICES = '__all__'
const MAX_COMPOSE_LOG_LINES = 2000
const MAX_COMPOSE_LOG_BYTES = 2 * 1024 * 1024
const textEncoder = new TextEncoder()

function utf8ByteLength(text: string): number {
  return textEncoder.encode(text).length
}

const { t } = useI18n()
const toast = useToast()
const agentStore = useAgentStore()
const { diagnoseComposeFailure, cancelPreparation } = useDiagnosis()

const props = defineProps<{
  visible: boolean
  projectName: string
  services: string[]
  nodeId?: string
  nodeName?: string
}>()

const emit = defineEmits<{
  'update:visible': [value: boolean]
}>()

const dialogVisible = computed({
  get: () => props.visible,
  set: (val) => emit('update:visible', val),
})

const serviceOptions = computed(() =>
  Array.from(new Set(props.services.map((service) => service.trim()).filter(Boolean))).sort(),
)

const logs = ref<LogEntry[]>([])
const searchQuery = ref('')
const autoScroll = ref(true)
const colorizeLogs = ref(true)
const isConnected = ref(false)
const logsRef = ref<HTMLElement>()
const showAllLogs = ref(false)
const levelFilter = ref<LogFilter>('all')
const showTimestamps = ref(true)
const fullscreen = ref(false)
const historyLoading = ref(false)
const historyLoadFailed = ref(false)
const truncated = ref(false)
const selectedService = ref(ALL_SERVICES)

let connection: AbortController | undefined
let retainedBytes = 0
let generation = 0

const filteredLogs = computed(() => filterLogEntries(logs.value, levelFilter.value, searchQuery.value))
const levelCounts = computed(() => countLogLevels(logs.value))
const dialogContentClass = computed(() => {
  const base = 'sm:max-w-[900px] max-h-[90vh] flex flex-col'
  if (!fullscreen.value) return base
  return `${base} w-screen h-[100dvh] max-h-none max-w-none sm:max-w-none rounded-none`
})

async function scrollToBottom() {
  if (autoScroll.value && logsRef.value) {
    await nextTick()
    logsRef.value.scrollTop = logsRef.value.scrollHeight
  }
}

watch(logs, scrollToBottom, { deep: true })

function handleOpen() {
  if (!props.projectName) return
  showAllLogs.value = false
  connectLogs()
}

function connectLogs() {
  cleanupLogs()
  if (!props.projectName) return
  const gen = ++generation
  const controller = new AbortController()
  connection = controller
  const { signal } = controller
  const follow = !showAllLogs.value
  const entries: LogEntry[] = []
  logs.value = []
  retainedBytes = 0
  isConnected.value = false
  historyLoading.value = !follow
  historyLoadFailed.value = false
  truncated.value = false
  const service = selectedService.value === ALL_SERVICES ? undefined : selectedService.value
  let historyBytes = 0
  let budgetReached = false

  const isCurrent = () => !signal.aborted && gen === generation
  const finishHistoryBudget = () => {
    if (!budgetReached || follow || gen !== generation) return false
    logs.value = entries
    historyLoading.value = false
    isConnected.value = false
    return true
  }

  void (async () => {
    try {
      await composeApi.streamLogs({
        project: props.projectName,
        follow,
        // Request one extra sentinel line so a project with >MAX lines triggers the budget guard.
        tail: follow ? undefined : MAX_COMPOSE_LOG_LINES + 1,
        timestamps: showTimestamps.value,
        service,
        nodeId: props.nodeId,
        signal,
        onOpen: () => {
          if (isCurrent()) isConnected.value = true
        },
        onLine: (line) => {
          if (budgetReached || !isCurrent() || !line) return
          const entry = line.replace(/\\n/g, '\n').replace(/\\r/g, '\r')
          const lineBytes = utf8ByteLength(entry) + 1
          if (follow) {
            logs.value.push(makeLogEntry(entry))
            retainedBytes += lineBytes
            while (logs.value.length > MAX_COMPOSE_LOG_LINES || retainedBytes > MAX_COMPOSE_LOG_BYTES) {
              const removed = logs.value.shift()
              if (!removed) break
              retainedBytes = Math.max(0, retainedBytes - utf8ByteLength(removed.raw) - 1)
              truncated.value = true
            }
            return
          }
          if (entries.length >= MAX_COMPOSE_LOG_LINES || historyBytes + lineBytes > MAX_COMPOSE_LOG_BYTES) {
            truncated.value = true
            budgetReached = true
            controller.abort()
            return
          }
          entries.push(makeLogEntry(entry))
          historyBytes += lineBytes
        },
      })
      if (finishHistoryBudget()) return
      if (!isCurrent()) return
      if (follow) {
        isConnected.value = false
      } else {
        logs.value = entries
        historyLoading.value = false
      }
    } catch {
      if (finishHistoryBudget()) return
      if (!isCurrent()) return
      isConnected.value = false
      historyLoading.value = false
      if (!follow) historyLoadFailed.value = true
    }
  })()
}

function cleanupLogs() {
  generation++
  connection?.abort()
  connection = undefined
  isConnected.value = false
}

function handleClose() {
  cleanupLogs()
  cancelPreparation()
  fullscreen.value = false
  dialogVisible.value = false
}

function handleModeChange() {
  connectLogs()
}

watch(showTimestamps, () => {
  if (props.visible && props.projectName) connectLogs()
})

function diagnoseProjectLogs() {
  // Preserve an explicit empty nodeId (Master in All-Nodes view); only fall back when omitted.
  const nodeId = props.nodeId ?? getTargetNodeId()
  // Redact the full retained log first so markers outside the active filter still mask body lines.
  const redactedEntries = redactDiagnosticText(buildLogText(logs.value))
    .split('\n')
    .map((line) => makeLogEntry(line))
  const filterActive = levelFilter.value !== 'all' || searchQuery.value.trim() !== ''
  const outputEntries = filterActive
    ? filterLogEntries(redactedEntries, levelFilter.value, searchQuery.value)
    : redactedEntries
  void diagnoseComposeFailure({
    projectName: props.projectName,
    action: 'logs',
    output: buildLogText(outputEntries),
    nodeId,
    nodeName: props.nodeName,
  })
}

function clearLogs() {
  logs.value = []
  retainedBytes = 0
  truncated.value = false
}

function exportLogs() {
  if (filteredLogs.value.length === 0 || historyLoading.value) return
  try {
    const text = buildLogText(filteredLogs.value)
    const blob = new Blob([text], { type: 'text/plain;charset=utf-8' })
    const url = URL.createObjectURL(blob)
    try {
      const anchor = document.createElement('a')
      anchor.href = url
      anchor.download = buildLogFilename(props.projectName || 'compose', new Date())
      document.body.appendChild(anchor)
      anchor.click()
      anchor.remove()
    } finally {
      URL.revokeObjectURL(url)
    }
  } catch {
    toast.error(t('container.exportLogsFailed'))
  }
}

watch(
  () => props.projectName,
  () => {
    selectedService.value = ALL_SERVICES
  },
)

watch(
  [() => props.visible, () => props.projectName, () => props.nodeId, selectedService],
  ([visible], previous) => {
    const [prevVisible, prevProject, prevNode] = previous ?? []
    const contextChanged = !previous
      || prevProject !== props.projectName
      || prevNode !== props.nodeId
      || (!prevVisible && visible)
    cancelPreparation()
    if (visible && props.projectName) {
      if (contextChanged) handleOpen()
      else connectLogs()
    } else {
      cleanupLogs()
      fullscreen.value = false
    }
  },
  { immediate: true },
)

onUnmounted(() => {
  cleanupLogs()
  cancelPreparation()
})
</script>

<template>
  <Dialog v-model:open="dialogVisible">
    <DialogContent :class="dialogContentClass" data-testid="compose-logs-dialog-content" @interact-outside.prevent>
      <DialogHeader class="pr-8">
        <div class="flex items-start justify-between gap-3">
          <div class="min-w-0">
            <DialogTitle class="truncate">{{ `${t('compose.projectLogsTitle')} - ${projectName}` }}<template v-if="nodeName"> ({{ nodeName }})</template></DialogTitle>
            <DialogDescription v-if="nodeName" class="mt-1 font-mono text-xs">
              {{ nodeName }}
            </DialogDescription>
          </div>
          <Button
            type="button"
            variant="ghost"
            size="icon-sm"
            class="shrink-0"
            data-testid="toggle-fullscreen"
            :aria-label="fullscreen ? t('container.logsRestore') : t('container.logsFullscreen')"
            :title="fullscreen ? t('container.logsRestore') : t('container.logsFullscreen')"
            @click="fullscreen = !fullscreen"
          >
            <Minimize2 v-if="fullscreen" />
            <Maximize2 v-else />
          </Button>
        </div>
      </DialogHeader>

      <div class="flex flex-col gap-3 flex-1 min-h-0">
        <div class="flex flex-wrap items-center gap-2">
          <Select v-model="selectedService">
            <SelectTrigger
              class="h-8 w-full sm:w-44"
              data-testid="service-select"
              :aria-label="t('compose.serviceFilter')"
            >
              <SelectValue :placeholder="t('compose.serviceFilter')" />
            </SelectTrigger>
            <SelectContent>
              <SelectItem :value="ALL_SERVICES">{{ t('compose.allServices') }}</SelectItem>
              <SelectItem v-for="service in serviceOptions" :key="service" :value="service">
                {{ service }}
              </SelectItem>
            </SelectContent>
          </Select>

          <div class="relative w-full sm:w-64">
            <Search class="absolute left-2.5 top-1/2 -translate-y-1/2 size-4 text-muted-foreground pointer-events-none" />
            <Input
              v-model="searchQuery"
              :placeholder="t('container.searchLogs')"
              class="pl-8 h-8"
            />
          </div>

          <div class="flex flex-wrap items-center gap-1" role="group">
            <Button
              type="button"
              size="sm"
              :variant="levelFilter === 'all' ? 'default' : 'outline'"
              :aria-pressed="levelFilter === 'all'"
              @click="levelFilter = 'all'"
            >
              {{ t('container.logFilterAll', { count: logs.length }) }}
            </Button>
            <Button
              type="button"
              size="sm"
              :variant="levelFilter === 'error' ? 'default' : 'outline'"
              :aria-pressed="levelFilter === 'error'"
              @click="levelFilter = 'error'"
            >
              {{ t('container.logFilterError', { count: levelCounts.error }) }}
            </Button>
            <Button
              type="button"
              size="sm"
              :variant="levelFilter === 'warnPlus' ? 'default' : 'outline'"
              :aria-pressed="levelFilter === 'warnPlus'"
              @click="levelFilter = 'warnPlus'"
            >
              {{ t('container.logFilterWarnPlus', { count: levelCounts.error + levelCounts.warn }) }}
            </Button>
          </div>
        </div>

        <div class="flex flex-wrap items-center justify-between gap-3">
          <div class="flex flex-wrap items-center gap-4">
            <div class="flex items-center gap-2">
              <span class="text-xs text-muted-foreground">{{ t('container.liveLogs') }}</span>
              <Switch v-model="showAllLogs" @update:model-value="handleModeChange" />
              <span class="text-xs text-muted-foreground">{{ t('container.allLogs') }}</span>
            </div>

            <div class="flex items-center gap-2">
              <Checkbox id="compose-logs-timestamps" v-model="showTimestamps" />
              <Label for="compose-logs-timestamps" class="text-xs font-normal cursor-pointer">
                {{ t('container.logTimestamps') }}
              </Label>
            </div>

            <div class="flex items-center gap-2">
              <Checkbox id="compose-logs-colorize" v-model="colorizeLogs" />
              <Label for="compose-logs-colorize" class="text-xs font-normal cursor-pointer">
                {{ t('container.colorizeLogs') }}
              </Label>
            </div>

            <div class="flex items-center gap-2">
              <Checkbox id="compose-logs-auto-scroll" v-model="autoScroll" :disabled="showAllLogs" />
              <Label for="compose-logs-auto-scroll" class="text-xs font-normal cursor-pointer">
                {{ t('container.autoScroll') }}
              </Label>
            </div>
          </div>

          <Button variant="outline" size="sm" data-testid="clear-logs" @click="clearLogs">
            <Trash2 />
            {{ t('container.clearLogs') }}
          </Button>
        </div>

        <div
          ref="logsRef"
          class="flex-1 min-h-0 overflow-auto rounded-lg border bg-zinc-950 p-3 font-mono text-xs leading-relaxed text-zinc-200"
        >
          <div v-if="filteredLogs.length === 0" class="py-16 text-center text-zinc-500">
            {{ t('compose.noProjectLogs') }}
          </div>
          <div
            v-for="(entry, index) in filteredLogs"
            :key="index"
            class="whitespace-pre-wrap break-all px-1 py-0.5 rounded hover:bg-zinc-900/80"
            v-html="renderLogLine(entry.raw, { colorize: colorizeLogs, searchQuery })"
          />
        </div>

        <div class="flex flex-wrap items-center justify-between gap-2 text-xs text-muted-foreground">
          <span v-if="showAllLogs && historyLoading" class="inline-flex items-center gap-1.5">
            <Loader2 class="size-3.5 animate-spin" />
            {{ t('container.historyLoading') }}
          </span>
          <span v-else-if="showAllLogs && historyLoadFailed" class="inline-flex items-center gap-1.5 text-destructive">
            <XCircle class="size-3.5" />
            {{ t('container.historyLoadFailed') }}
          </span>
          <span
            v-else-if="showAllLogs"
            class="inline-flex items-center gap-1.5 text-emerald-600 dark:text-emerald-400"
          >
            <CheckCircle2 class="size-3.5" />
            {{ t('container.historyLoaded') }}
          </span>
          <span
            v-else-if="isConnected"
            class="inline-flex items-center gap-1.5 text-emerald-600 dark:text-emerald-400"
          >
            <CheckCircle2 class="size-3.5" />
            {{ t('container.connected') }}
          </span>
          <span v-else class="inline-flex items-center gap-1.5 text-destructive">
            <XCircle class="size-3.5" />
            {{ t('container.disconnected') }}
          </span>
          <span
            v-if="truncated"
            data-testid="logs-truncated"
            class="inline-flex items-center gap-1.5 text-amber-600 dark:text-amber-400"
          >
            <AlertTriangle class="size-3.5" />
            {{ t('compose.logsTruncated') }}
          </span>

          <span class="flex flex-wrap items-center gap-2 tabular-nums">
            <span>{{ t('container.logLevelCounts', { error: levelCounts.error, warn: levelCounts.warn }) }}</span>
            <span>·</span>
            <span>{{ t('container.filteredLineCount', { shown: filteredLogs.length, total: logs.length }) }}</span>
          </span>
        </div>
      </div>

      <DialogFooter class="sm:justify-between">
        <div class="flex flex-wrap items-center gap-2">
          <Button
            variant="outline"
            :disabled="filteredLogs.length === 0 || historyLoading"
            data-testid="export-logs"
            @click="exportLogs"
          >
            <Download />
            {{ t('container.exportLogs') }}
          </Button>
          <Button
            variant="outline"
            data-testid="diagnose-logs"
            :disabled="historyLoading || agentStore.isBusy"
            @click="diagnoseProjectLogs"
          >
            <Sparkles />
            {{ t('agent.diagnose') }}
          </Button>
        </div>
        <Button variant="outline" @click="handleClose">{{ t('common.close') }}</Button>
      </DialogFooter>
    </DialogContent>
  </Dialog>
</template>
