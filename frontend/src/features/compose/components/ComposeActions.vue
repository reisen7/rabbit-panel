<script setup lang="ts">
import { ref, watch, nextTick } from 'vue'
import { Download, FileText, Loader2, Play, RotateCw, Sparkles, Square, Terminal, X } from 'lucide-vue-next'
import { useI18n } from '@/composables/useI18n'
import { renderLogBlock } from '@/utils/logHighlight'
import { Badge } from '@/components/ui/badge'
import type { ComposeAction, ActionResult } from '../action'
import { Button } from '@/components/ui/button'
import {
  Tooltip,
  TooltipContent,
  TooltipProvider,
  TooltipTrigger,
} from '@/components/ui/tooltip'

const { t } = useI18n()

const props = defineProps<{
  projectName: string | null
  output: string
  loading?: boolean
  startedAt?: number
  currentAction?: ComposeAction
  disabled?: boolean
  result?: ActionResult | null
  status?: 'running' | 'partial' | 'stopped' | 'unknown'
}>()

const emit = defineEmits<{
  (e: 'action', action: ComposeAction): void
  (e: 'clear'): void
  (e: 'diagnose'): void
  (e: 'logs'): void
}>()

const outputEl = ref<HTMLElement | null>(null)
const stickToBottom = ref(true)
const elapsedSeconds = ref(0)

watch([() => props.loading, () => props.startedAt], ([running, startedAt], _, onCleanup) => {
  elapsedSeconds.value = 0
  if (!running) return
  const start = startedAt ?? Date.now()
  const updateElapsed = () => {
    elapsedSeconds.value = Math.max(0, Math.floor((Date.now() - start) / 1000))
  }
  updateElapsed()
  const timer = setInterval(updateElapsed, 1000)
  onCleanup(() => clearInterval(timer))
}, { immediate: true })

function handleOutputScroll() {
  const el = outputEl.value
  if (!el) return
  stickToBottom.value = el.scrollTop + el.clientHeight >= el.scrollHeight - 24
}

watch(() => props.output, () => {
  if (!stickToBottom.value) return
  nextTick(() => {
    if (outputEl.value) outputEl.value.scrollTop = outputEl.value.scrollHeight
  })
})

function handleAction(action: ComposeAction) {
  if (!props.projectName || props.loading || props.disabled) return
  emit('action', action)
}
</script>

<template>
  <TooltipProvider>
    <div class="flex flex-col shrink-0 gap-3">
      <div class="flex flex-wrap items-center gap-2">
        <Tooltip>
          <TooltipTrigger as-child>
            <span>
              <Button
                size="sm"
                class="bg-emerald-600 text-white hover:bg-emerald-600/90"
                :disabled="!projectName || loading || disabled || status === 'running'"
                @click="handleAction('up')"
              >
                <Loader2 v-if="loading && currentAction === 'up'" class="animate-spin" />
                <Play v-else />
                {{ t('compose.up') }}
              </Button>
            </span>
          </TooltipTrigger>
          <TooltipContent v-if="status === 'running'">项目已在运行中</TooltipContent>
        </Tooltip>

        <Tooltip>
          <TooltipTrigger as-child>
            <span>
              <Button
                size="sm"
                variant="destructive"
                :disabled="!projectName || loading || disabled || status === 'stopped'"
                @click="handleAction('down')"
              >
                <Loader2 v-if="loading && currentAction === 'down'" class="animate-spin" />
                <Square v-else />
                {{ t('compose.down') }}
              </Button>
            </span>
          </TooltipTrigger>
          <TooltipContent v-if="status === 'stopped'">项目未运行</TooltipContent>
        </Tooltip>

        <Tooltip>
          <TooltipTrigger as-child>
            <span>
              <Button
                size="sm"
                variant="outline"
                class="text-amber-600 dark:text-amber-400"
                :disabled="!projectName || loading || disabled || status === 'stopped'"
                @click="handleAction('restart')"
              >
                <Loader2 v-if="loading && currentAction === 'restart'" class="animate-spin" />
                <RotateCw v-else />
                {{ t('compose.restart') }}
              </Button>
            </span>
          </TooltipTrigger>
          <TooltipContent v-if="status === 'stopped'">项目未运行</TooltipContent>
        </Tooltip>

        <Button
          size="sm"
          variant="outline"
          :disabled="!projectName || loading || disabled"
          @click="handleAction('pull')"
        >
          <Loader2 v-if="loading && currentAction === 'pull'" class="animate-spin" />
          <Download v-else />
          {{ t('compose.pull') }}
        </Button>

        <Button
          size="sm"
          variant="outline"
          :disabled="!projectName"
          data-testid="project-logs-button"
          @click="emit('logs')"
        >
          <FileText />
          {{ t('compose.projectLogs') }}
        </Button>

        <Button
          v-if="output && !loading"
          size="sm"
          variant="ghost"
          data-testid="diagnose-compose-output"
          @click="emit('diagnose')"
        >
          <Sparkles class="size-3.5" />
          {{ t('compose.aiDiagnose') }}
        </Button>

        <Button v-if="(output || result) && !loading" size="sm" variant="ghost" @click="emit('clear')">
          <X />
          {{ t('compose.clearOutput') }}
        </Button>
      </div>

      <div v-if="output || loading || result" class="rounded-lg border overflow-hidden">
        <div class="flex items-center gap-1.5 px-3 py-1.5 bg-muted/50 border-b text-xs font-medium">
          <Terminal class="size-3.5 text-muted-foreground" />
          <span>{{ t('compose.output') }}</span>
          <Badge v-if="loading" variant="info" class="tabular-nums">{{ t('compose.executing') }} {{ elapsedSeconds }} s</Badge>
          <Badge v-else-if="result === 'unknown'" role="status" variant="warning" class="whitespace-normal">
            {{ t('compose.actionUnknown') }}
          </Badge>
          <Badge v-else-if="result === 'failed'" role="status" variant="destructive">{{ t('compose.actionFailed') }}</Badge>
          <Badge v-else-if="result === 'success'" role="status" variant="success">{{ t('compose.actionSuccess') }}</Badge>
        </div>
        <div ref="outputEl" class="max-h-[140px] overflow-auto bg-zinc-950 text-zinc-100" @scroll="handleOutputScroll">
          <pre
            v-if="output"
            class="m-0 p-3 font-mono text-xs leading-relaxed whitespace-pre-wrap break-all"
            v-html="renderLogBlock(output, { colorize: true })"
          />
          <div v-else-if="loading" class="flex items-center justify-center gap-2 p-4 text-xs text-zinc-400">
            <Loader2 class="size-4 animate-spin" />
            <span>{{ t('compose.executing') }}</span>
          </div>
        </div>
      </div>
    </div>
  </TooltipProvider>
</template>
