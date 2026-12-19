<script setup lang="ts">
import { computed } from 'vue'
import { ArrowRight, ArrowUp, ChevronRight, Copy } from 'lucide-vue-next'
import { Button } from '@/components/ui/button'
import { Input } from '@/components/ui/input'
import { useI18n } from '@/composables/useI18n'
import { useToast } from '@/composables/useToast'
import { copyText } from '@/utils/clipboard'
import { resolveDirectoryPath } from '../sftpPath'

const props = defineProps<{ currentPath: string; loading: boolean }>()
const draft = defineModel<string>({ required: true })
const emit = defineEmits<{ navigate: [path: string] }>()
const { t } = useI18n()
const toast = useToast()
const segments = computed(() => props.currentPath.split('/').filter(Boolean))
const normalizedDraft = computed(() => draft.value.replace(/^\s+(?=\/)/, ''))
const canGo = computed(() => !props.loading && !!normalizedDraft.value.trim())

function goToPath() {
  if (!canGo.value) return
  emit('navigate', resolveDirectoryPath(props.currentPath, normalizedDraft.value))
}

function handlePathKey(event: KeyboardEvent) {
  // Keep Escape away from the dialog, but let the IME consume both keys natively.
  if (event.key !== 'Enter' && event.key !== 'Escape') return
  if (event.key === 'Escape') event.stopPropagation()
  if (event.isComposing || event.keyCode === 229) return

  event.preventDefault()
  if (event.key === 'Enter') goToPath()
  else draft.value = props.currentPath
}

function selectPath(event: FocusEvent) {
  if (event.target instanceof HTMLInputElement) event.target.select()
}

async function copyPath() {
  if (await copyText(draft.value)) toast.success(t('file.pathCopied'))
  else toast.error(t('file.pathCopyFailed'))
}
</script>

<template>
  <div class="flex flex-wrap items-center gap-2 rounded-lg border bg-muted/40 px-3 py-2 shrink-0">
    <div class="flex min-w-0 flex-1 basis-64 items-center gap-1.5">
      <Button
        type="button" variant="outline" size="sm"
        :aria-label="t('file.parentDir')" :title="t('file.parentDir')"
        :disabled="loading || currentPath === '/'"
        @click="emit('navigate', resolveDirectoryPath(currentPath, '..'))"
      >
        <ArrowUp />
        {{ t('file.parentDirShort') }}
      </Button>
      <Input
        v-model="draft"
        type="text"
        class="h-8 flex-1 font-mono text-xs md:text-xs"
        autocomplete="off" autocapitalize="off" spellcheck="false"
        :aria-label="t('file.directoryPath')" :title="t('file.pathHint')" :placeholder="t('file.pathHint')"
        :readonly="loading"
        @focus="selectPath"
        @keydown="handlePathKey"
      />
      <Button
        type="button" variant="outline" size="icon-sm"
        :aria-label="t('file.copyPath')" :title="t('file.copyPath')" :disabled="!draft.trim()"
        @click="copyPath"
      >
        <Copy />
      </Button>
      <Button
        type="button" size="icon-sm"
        :aria-label="t('file.goToPath')" :title="t('file.goToPath')" :disabled="!canGo"
        @click="goToPath"
      >
        <ArrowRight />
      </Button>
    </div>
    <slot />
    <nav
      v-if="segments.length" :aria-label="t('file.directoryPath')"
      class="flex w-full min-w-0 items-center gap-1 overflow-x-auto whitespace-nowrap font-mono text-xs"
    >
      <Button type="button" variant="plain" class="rounded px-1.5 hover:bg-accent" @click="emit('navigate', '/')">
        /
      </Button>
      <template v-for="(segment, index) in segments" :key="index">
        <ChevronRight class="size-3.5 shrink-0 text-muted-foreground" />
        <Button
          type="button" variant="plain" class="rounded px-1.5 hover:bg-accent disabled:opacity-100"
          :disabled="index === segments.length - 1"
          @click="emit('navigate', '/' + segments.slice(0, index + 1).join('/'))"
        >
          {{ segment }}
        </Button>
      </template>
    </nav>
  </div>
</template>
