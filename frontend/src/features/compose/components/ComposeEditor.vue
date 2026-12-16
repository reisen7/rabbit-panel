<script setup lang="ts">
import { ref, computed, nextTick, onUnmounted, watch } from 'vue'
import { useResizeObserver } from '@vueuse/core'
import { AlertTriangle, ChevronDown, ChevronUp, Loader2, Save, Search, Upload, X } from 'lucide-vue-next'
import { useI18n } from '@/composables/useI18n'
import { useToast } from '@/composables/useToast'
import { Button } from '@/components/ui/button'
import { FilePicker, Input } from '@/components/ui/input'
import { Textarea } from '@/components/ui/textarea'

const { t } = useI18n()
const toast = useToast()

const props = defineProps<{
  projectName: string | null
  content: string
  loading?: boolean
  saving?: boolean
  saveDisabled?: boolean
}>()

const emit = defineEmits<{
  (e: 'save', content: string): void
  (e: 'change', content: string): void
}>()

const localContent = ref('')
const originalContent = ref('')
const filePicker = ref<InstanceType<typeof FilePicker>>()

const findOpen = ref(false)
const query = ref('')
const matchIndex = ref(0)
const findField = ref<InstanceType<typeof Input>>()
const findInput = computed(() => findField.value?.$el as HTMLInputElement | undefined)
const editor = ref<InstanceType<typeof Textarea>>()
const textarea = computed(() => editor.value?.$el as HTMLTextAreaElement | undefined)
const highlight = ref<HTMLDivElement>()

// 浏览器会把 textarea 中的换行统一为 LF。只规范查找用的副本，保留草稿原文。
const searchText = computed(() => localContent.value.replace(/\r\n?/g, '\n'))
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
watch([current, query, localContent], revealMatch, { flush: 'post' })

const hasChanges = computed(() => localContent.value !== originalContent.value)

const lineCount = computed(() => {
  if (!localContent.value) return 0
  return localContent.value.split('\n').length
})

// Only the confirmed content from the parent advances the saved baseline.
watch([() => props.projectName, () => props.content], ([, content]) => {
  localContent.value = content
  originalContent.value = content
}, { immediate: true })

watch(() => props.projectName, () => {
  findOpen.value = false
  query.value = ''
})

function handleInput() {
  emit('change', localContent.value)
}

const canSave = computed(() =>
  hasChanges.value && !!props.projectName && !props.saving && !props.loading && !props.saveDisabled
)

function handleSave() {
  if (!canSave.value) return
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
  getContent: () => localContent.value,
  loadDraft: (content: string) => {
    localContent.value = content
  },
  resetChanges: () => {
    localContent.value = originalContent.value
  },
  setContent: (content: string) => {
    localContent.value = content
    originalContent.value = content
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
        <Loader2 v-if="saving" class="animate-spin" />
        <Save v-else />
        {{ t('common.save') }}
      </Button>
      <Button
        size="sm"
        variant="outline"
        :disabled="!projectName || loading || saving"
        @click="triggerUpload"
      >
        <Upload />
        {{ t('compose.upload') }}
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
      <span v-if="hasChanges" class="inline-flex items-center gap-1.5 text-xs text-amber-600 dark:text-amber-400">
        <AlertTriangle class="size-3.5" />
        {{ t('compose.unsavedChanges') }}
      </span>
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

    <div class="relative flex-1 min-h-0 m-3">
      <Textarea
        ref="editor"
        v-model="localContent"
        :placeholder="t('compose.editorPlaceholder')"
        :disabled="!projectName || loading || saving"
        :class="[textStyle, 'min-h-0 h-full resize-none']"
        @input="handleInput"
        @scroll="syncScroll"
      />
      <div
        v-if="current !== undefined"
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
