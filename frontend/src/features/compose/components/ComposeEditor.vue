<script setup lang="ts">
import { ref, computed, nextTick, onUnmounted, watch } from 'vue'
import { useResizeObserver } from '@vueuse/core'
import { AlertTriangle, ChevronDown, ChevronUp, Eye, EyeOff, Loader2, Save, Search, Upload, X } from 'lucide-vue-next'
import { useI18n } from '@/composables/useI18n'
import { useToast } from '@/composables/useToast'
import { Button } from '@/components/ui/button'
import { FilePicker, Input } from '@/components/ui/input'
import { Textarea } from '@/components/ui/textarea'
import { maskDotEnvSecrets, validateComposeYaml } from '../validation'

const { t } = useI18n()
const toast = useToast()

const props = defineProps<{
  projectName: string | null
  content: string
  loading?: boolean
  saving?: boolean
  saveDisabled?: boolean
  envContent?: string
  envExists?: boolean
  envLoading?: boolean
  envSaving?: boolean
  envSaveDisabled?: boolean
}>()

const emit = defineEmits<{
  (e: 'save', content: string): void
  (e: 'change', content: string): void
  (e: 'save-env', content: string): void
  (e: 'change-env', content: string): void
}>()

const localContent = ref('')
const originalContent = ref('')
const localEnvContent = ref('')
const originalEnvContent = ref('')
const activeTab = ref<'compose' | 'env'>('compose')
const maskEnv = ref(false)
const filePicker = ref<InstanceType<typeof FilePicker>>()

const findOpen = ref(false)
const query = ref('')
const matchIndex = ref(0)
const findField = ref<InstanceType<typeof Input>>()
const findInput = computed(() => findField.value?.$el as HTMLInputElement | undefined)
const composeEditor = ref<InstanceType<typeof Textarea>>()
const envEditor = ref<InstanceType<typeof Textarea>>()
const textarea = computed(() => {
  const el = activeTab.value === 'env' ? envEditor.value : composeEditor.value
  return el?.$el as HTMLTextAreaElement | undefined
})
const highlight = ref<HTMLDivElement>()

const activeContent = computed(() => (activeTab.value === 'env' ? localEnvContent.value : localContent.value))
// 浏览器会把 textarea 中的换行统一为 LF。只规范查找用的副本，保留草稿原文。
const searchText = computed(() => activeContent.value.replace(/\r\n?/g, '\n'))
const matches = computed(() => {
  const offsets: number[] = []
  if (!query.value) return offsets
  const literal = query.value.replace(/[.*+?^${}()|[\]\\]/g, '\\$&')
  const pattern = new RegExp(literal, 'gi')
  for (const match of searchText.value.matchAll(pattern)) offsets.push(match.index)
  return offsets
})
const current = computed(() => matches.value[matchIndex.value])
const textStyle = 'font-mono text-[13px] md:text-sm leading-relaxed px-3 py-2 [tab-size:2] whitespace-pre-wrap [overflow-wrap:break-word]'

async function openFind() {
  if (!props.projectName || props.loading) return
  const el = textarea.value
  if (el && !findOpen.value) {
    const selection = el.value.slice(el.selectionStart, el.selectionEnd)
    if (selection && !selection.includes('\n')) query.value = selection
  }
  findOpen.value = true
  await nextTick()
  findInput.value?.focus()
  findInput.value?.select()
}

function closeFind() {
  const el = textarea.value
  if (el && document.activeElement !== el) {
    if (current.value !== undefined) el.setSelectionRange(current.value, current.value + query.value.length)
    el.focus({ preventScroll: true })
  }
  findOpen.value = false
  query.value = ''
}

function moveMatch(step: number) {
  const count = matches.value.length
  if (!count) return
  matchIndex.value = (matchIndex.value + step + count) % count
  findInput.value?.focus()
  if (count === 1) revealMatch()
}

function handleKeydown(event: KeyboardEvent) {
  if (event.isComposing) return
  if ((event.ctrlKey || event.metaKey) && !event.altKey && event.key.toLowerCase() === 'f') {
    event.preventDefault()
    openFind()
  } else if (findOpen.value && event.key === 'Escape') {
    event.preventDefault()
    event.stopPropagation()
    closeFind()
  } else if (event.target === findInput.value && event.key === 'Enter') {
    event.preventDefault()
    moveMatch(event.shiftKey ? -1 : 1)
  }
}

// 高亮层与文本框共享排版和可视宽度，软换行后仍可准确定位，搜索框不会失焦。
function syncScroll() {
  const el = textarea.value
  if (!el || !highlight.value) return
  highlight.value.scrollTop = el.scrollTop
  highlight.value.scrollLeft = el.scrollLeft
}

function revealMatch() {
  const el = textarea.value
  const layer = highlight.value
  const mark = layer?.querySelector('mark')
  if (!el || !layer || !mark) return
  layer.style.width = el.clientWidth + 'px'
  if (document.activeElement !== el) {
    const top = mark.offsetTop
    if (top < el.scrollTop || top + mark.offsetHeight > el.scrollTop + el.clientHeight) {
      el.scrollTop = top - (el.clientHeight - mark.offsetHeight) / 2
    }
  }
  syncScroll()
}

useResizeObserver(textarea, revealMatch)
watch(query, () => { matchIndex.value = 0 })
watch(matches, (items) => {
  if (matchIndex.value >= items.length) matchIndex.value = 0
})
watch([current, query, activeContent], revealMatch, { flush: 'post' })

const hasChanges = computed(() => localContent.value !== originalContent.value)
const hasEnvChanges = computed(() => localEnvContent.value !== originalEnvContent.value)
const currentHasChanges = computed(() => (activeTab.value === 'env' ? hasEnvChanges.value : hasChanges.value))
const validation = computed(() => validateComposeYaml(localContent.value, localEnvContent.value))
const maskedEnvContent = computed(() => maskDotEnvSecrets(localEnvContent.value))

const lineCount = computed(() => {
  if (!activeContent.value) return 0
  return activeContent.value.split('\n').length
})

// Only the confirmed content from the parent advances the saved baseline.
watch([() => props.projectName, () => props.content], ([, content]) => {
  localContent.value = content
  originalContent.value = content
}, { immediate: true })

watch([() => props.projectName, () => props.envContent], ([, content]) => {
  const value = content ?? ''
  localEnvContent.value = value
  originalEnvContent.value = value
}, { immediate: true })

watch(() => props.projectName, () => {
  findOpen.value = false
  query.value = ''
  activeTab.value = 'compose'
  maskEnv.value = false
})

function handleInput() {
  emit('change', localContent.value)
}

function handleEnvInput(event: Event) {
  const target = event.target as HTMLTextAreaElement | null
  emit('change-env', target ? target.value : localEnvContent.value)
}

function switchToEnv() {
  activeTab.value = 'env'
  maskEnv.value = false
}

const canSaveCompose = computed(() =>
  hasChanges.value && !!props.projectName && !props.saving && !props.loading && !props.saveDisabled
)
const canSaveEnv = computed(() =>
  hasEnvChanges.value && !!props.projectName && !props.envSaving && !props.envLoading
  && !props.envSaveDisabled && !props.loading && !props.saving
)
const canSave = computed(() => (activeTab.value === 'env' ? canSaveEnv.value : canSaveCompose.value))
const currentSaving = computed(() => (activeTab.value === 'env' ? !!props.envSaving : !!props.saving))

function handleSave() {
  if (!canSave.value) return
  if (activeTab.value === 'env') {
    emit('save-env', localEnvContent.value)
    return
  }
  emit('save', localContent.value)
}

function triggerUpload() {
  filePicker.value?.open()
}

let uploadVersion = 0
function invalidateUpload() {
  uploadVersion++
}

watch([() => props.projectName, () => props.loading, () => props.saving, localContent], invalidateUpload, { flush: 'sync' })
onUnmounted(invalidateUpload)

function handleFileSelect(file: File) {
  const version = ++uploadVersion
  const project = props.projectName
  const reader = new FileReader()
  reader.onload = (e) => {
    if (version !== uploadVersion || project !== props.projectName || props.loading || props.saving) return
    const content = e.target?.result as string
    if (content) {
      localContent.value = content
      emit('change', content)
      toast.success(t('compose.uploadSuccess'))
    }
  }
  reader.onerror = () => {
    if (version === uploadVersion) toast.error(t('compose.uploadFailed'))
  }
  reader.readAsText(file)
}

defineExpose({
  hasChanges,
  hasEnvChanges,
  getContent: () => localContent.value,
  getEnvContent: () => localEnvContent.value,
  loadDraft: (content: string) => {
    localContent.value = content
  },
  loadEnvDraft: (content: string) => {
    localEnvContent.value = content
  },
  resetChanges: () => {
    localContent.value = originalContent.value
  },
  resetEnvChanges: () => {
    localEnvContent.value = originalEnvContent.value
  },
  applyDraft: (content: string, env?: string) => {
    localContent.value = content
    if (env !== undefined) localEnvContent.value = env
  },
  setContent: (content: string) => {
    localContent.value = content
    originalContent.value = content
  },
  setEnvContent: (content: string) => {
    localEnvContent.value = content
    originalEnvContent.value = content
  },
})
</script>

<template>
  <div class="flex flex-col flex-1 min-h-0 h-full overflow-hidden" @keydown="handleKeydown">
    <div class="flex flex-wrap items-center gap-2.5 px-3 py-2.5 border-b bg-card">
      <Button
        size="sm"
        :disabled="!canSave"
        @click="handleSave"
      >
        <Loader2 v-if="currentSaving" class="animate-spin" />
        <Save v-else />
        {{ t('common.save') }}
      </Button>
      <Button
        v-if="activeTab === 'compose'"
        size="sm"
        variant="outline"
        :disabled="!projectName || loading || saving"
        @click="triggerUpload"
      >
        <Upload />
        {{ t('compose.upload') }}
      </Button>
      <Button
        v-if="activeTab === 'env'"
        type="button"
        size="sm"
        variant="outline"
        :aria-pressed="maskEnv"
        data-testid="toggle-env-mask"
        :disabled="!projectName || envLoading"
        @click="maskEnv = !maskEnv"
      >
        <Eye v-if="maskEnv" />
        <EyeOff v-else />
        {{ maskEnv ? t('compose.showEnvValues') : t('compose.maskEnvSecrets') }}
      </Button>
      <Button
        type="button"
        size="sm"
        variant="outline"
        :aria-expanded="findOpen"
        :title="t('compose.findInFile') + ' (Ctrl / ⌘ + F)'"
        :disabled="!projectName || loading"
        @click="findOpen ? closeFind() : openFind()"
      >
        <Search />
        {{ t('common.search') }}
      </Button>
      <FilePicker ref="filePicker" accept=".yml,.yaml" @select="handleFileSelect" />
      <span v-if="currentHasChanges" class="inline-flex items-center gap-1.5 text-xs text-amber-600 dark:text-amber-400">
        <AlertTriangle class="size-3.5" />
        {{ activeTab === 'env' ? t('compose.envUnsavedChanges') : t('compose.unsavedChanges') }}
      </span>
    </div>

    <div
      v-if="projectName"
      role="tablist"
      class="flex items-center gap-1 px-3 pt-2 border-b bg-muted/20"
    >
      <Button
        variant="plain"
        type="button"
        role="tab"
        data-testid="tab-compose"
        :aria-selected="activeTab === 'compose'"
        class="inline-flex items-center gap-1.5 rounded-t-md border border-b-0 px-3 py-1.5 text-xs font-medium transition-colors"
        :class="activeTab === 'compose' ? 'bg-background text-foreground' : 'border-transparent text-muted-foreground hover:text-foreground'"
        @click="activeTab = 'compose'"
      >
        docker-compose.yml
        <span
          v-if="hasChanges"
          data-testid="compose-unsaved-dot"
          class="size-1.5 rounded-full bg-amber-500"
          :title="t('compose.unsavedChanges')"
        />
      </Button>
      <Button
        variant="plain"
        type="button"
        role="tab"
        data-testid="tab-env"
        :aria-selected="activeTab === 'env'"
        class="inline-flex items-center gap-1.5 rounded-t-md border border-b-0 px-3 py-1.5 text-xs font-medium transition-colors"
        :class="activeTab === 'env' ? 'bg-background text-foreground' : 'border-transparent text-muted-foreground hover:text-foreground'"
        @click="activeTab = 'env'"
      >
        .env
        <span
          v-if="hasEnvChanges"
          data-testid="env-unsaved-dot"
          class="size-1.5 rounded-full bg-amber-500"
          :title="t('compose.envUnsavedChanges')"
        />
        <span
          v-if="!envExists && !localEnvContent"
          data-testid="env-new-badge"
          class="rounded bg-muted px-1.5 py-0.5 text-[10px] uppercase tracking-wide text-muted-foreground"
        >
          {{ t('compose.envNew') }}
        </span>
      </Button>
    </div>

    <div v-if="findOpen" role="search" class="flex items-center gap-1 px-3 py-2 border-b bg-muted/30">
      <div class="flex flex-1 min-w-0 items-center gap-2 h-8 rounded-md border border-input bg-background px-2.5 focus-within:ring-2 focus-within:ring-ring/50">
        <Search class="size-3.5 shrink-0 text-muted-foreground" />
        <Input
          ref="findField"
          v-model="query"
          :placeholder="t('compose.findInFile')"
          :aria-label="t('compose.findInFile')"
          autocomplete="off"
          spellcheck="false"
          class="h-full flex-1 border-0 bg-transparent p-0 text-sm shadow-none focus-visible:ring-0 dark:bg-transparent"
        />
        <span v-if="query" role="status" class="shrink-0 text-xs tabular-nums" :class="matches.length ? 'text-muted-foreground' : 'text-destructive'">
          {{ matches.length ? `${matchIndex + 1} / ${matches.length}` : t('compose.noMatches') }}
        </span>
      </div>
      <Button
        type="button" variant="ghost" size="icon-sm"
        :disabled="!matches.length"
        :aria-label="t('compose.previousMatch')" :title="t('compose.previousMatch') + ' (Shift + Enter)'"
        @click="moveMatch(-1)"
      >
        <ChevronUp />
      </Button>
      <Button
        type="button" variant="ghost" size="icon-sm"
        :disabled="!matches.length"
        :aria-label="t('compose.nextMatch')" :title="t('compose.nextMatch') + ' (Enter)'"
        @click="moveMatch(1)"
      >
        <ChevronDown />
      </Button>
      <Button
        type="button" variant="ghost" size="icon-sm"
        :aria-label="t('common.close')" :title="t('common.close') + ' (Esc)'"
        @click="closeFind"
      >
        <X />
      </Button>
    </div>

    <template v-if="activeTab === 'compose' && projectName">
      <div
        v-if="validation.errors.length && localContent.trim() !== ''"
        role="alert"
        data-testid="yaml-error-banner"
        class="mx-3 mt-3 space-y-1 rounded-md border border-destructive/40 bg-destructive/10 px-3 py-2 text-xs text-destructive"
      >
        <div class="flex items-center gap-1.5 font-medium">
          <AlertTriangle class="size-3.5 shrink-0" />
          {{ t('compose.yamlInvalid') }}
        </div>
        <ul class="list-disc space-y-0.5 pl-5">
          <li v-for="(error, index) in validation.errors" :key="index">
            <span v-if="error.line" class="font-mono">L{{ error.line }}:{{ error.column ?? 1 }} </span>{{ error.message }}
          </li>
        </ul>
      </div>
      <div
        v-if="validation.missingVars.length"
        data-testid="missing-vars-banner"
        class="mx-3 mt-3 flex flex-wrap items-center gap-2 rounded-md border border-amber-500/40 bg-amber-500/10 px-3 py-2 text-xs text-amber-700 dark:text-amber-400"
      >
        <AlertTriangle class="size-3.5 shrink-0" />
        <span class="min-w-0 flex-1">{{ t('compose.missingEnvVars', { vars: validation.missingVars.join(', ') }) }}</span>
        <Button
          type="button"
          size="sm"
          variant="outline"
          data-testid="switch-to-env"
          @click="switchToEnv"
        >
          {{ t('compose.goToEnv') }}
        </Button>
      </div>
    </template>

    <div class="relative flex-1 min-h-0 m-3">
      <Textarea
        v-if="activeTab === 'compose'"
        ref="composeEditor"
        v-model="localContent"
        :placeholder="t('compose.editorPlaceholder')"
        :disabled="!projectName || loading || saving"
        :class="[textStyle, 'min-h-0 h-full resize-none']"
        @input="handleInput"
        @scroll="syncScroll"
      />
      <template v-else>
        <Textarea
          v-if="!maskEnv"
          ref="envEditor"
          v-model="localEnvContent"
          :placeholder="t('compose.envEditorPlaceholder')"
          :disabled="!projectName || loading || envLoading || envSaving"
          :class="[textStyle, 'min-h-0 h-full resize-none']"
          @input="handleEnvInput"
          @scroll="syncScroll"
        />
        <pre
          v-else
          data-testid="env-masked-preview"
          :class="[textStyle, 'min-h-0 h-full overflow-auto rounded-md border bg-muted/20 text-foreground']"
        >{{ maskedEnvContent }}</pre>
      </template>
      <div
        v-if="current !== undefined && !(activeTab === 'env' && maskEnv)"
        ref="highlight"
        aria-hidden="true"
        :class="[textStyle, 'find-layer pointer-events-none absolute inset-px overflow-hidden text-transparent']"
      >{{ searchText.slice(0, current) }}<mark class="rounded-sm bg-amber-400/45 text-transparent">{{ searchText.slice(current, current + query.length) }}</mark>{{ searchText.slice(current + query.length) }}</div>
    </div>

    <div class="flex items-center justify-end px-3 py-2 border-t bg-card">
      <span class="text-xs text-muted-foreground tabular-nums">
        {{ t('compose.lines') }}: {{ lineCount }}
      </span>
    </div>
  </div>
</template>

<style scoped>
/* 与 textarea 一样，为末尾换行保留空行，避免滚动到底时高亮错位。 */
.find-layer::after {
  content: '\200b';
}
</style>
