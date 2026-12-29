<script setup lang="ts">
import { computed, onUnmounted, ref, watch } from 'vue'
import { Loader2, Sparkles } from 'lucide-vue-next'
import { useI18n } from '@/composables/useI18n'
import {
  generateComposeConfig,
  isUnauthorizedError,
  type ComposeGeneratePayload,
  type ComposeGenerateResult,
} from '@/features/agent/api'
import { redactDiagnosticText } from '@/features/agent/diagnosis'
import { sanitizeComposeYamlForAi, stripDotEnvValues } from '../validation'
import { isAbortError } from '@/utils/sse'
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
import { Label } from '@/components/ui/label'
import { Textarea } from '@/components/ui/textarea'

const props = defineProps<{
  open: boolean
  existingYaml?: string
  existingEnv?: string
}>()

const emit = defineEmits<{
  (e: 'update:open', value: boolean): void
  (e: 'apply', result: ComposeGenerateResult): void
}>()

const { t, language } = useI18n()

const PROMPT_PRESETS = [
  { key: 'redis', labelKey: 'compose.aiGeneratePresets.redis' },
  { key: 'postgres', labelKey: 'compose.aiGeneratePresets.postgres' },
  { key: 'nginx', labelKey: 'compose.aiGeneratePresets.nginx' },
] as const

const prompt = ref('')
const includeContext = ref(false)
const generating = ref(false)
const errorMessage = ref('')

let controller: AbortController | null = null
let runVersion = 0

const hasExistingDraft = computed(() =>
  Boolean(props.existingYaml?.trim() || props.existingEnv?.trim()),
)
const canSubmit = computed(() => prompt.value.trim().length > 0 && !generating.value)

function cancelGeneration() {
  runVersion++
  controller?.abort()
  controller = null
  generating.value = false
}

function resetForm() {
  cancelGeneration()
  prompt.value = ''
  errorMessage.value = ''
  // Context sharing is strictly opt-in so existing drafts are never sent unexpectedly.
  includeContext.value = false
}

function handleOpenChange(open: boolean) {
  if (!open) cancelGeneration()
  emit('update:open', open)
}

function choosePreset(labelKey: string) {
  prompt.value = t(labelKey)
}

function buildPayload(): ComposeGeneratePayload {
  const payload: ComposeGeneratePayload = {
    prompt: prompt.value.trim(),
    language: language.value === 'en-US' ? 'en-US' : 'zh-CN',
  }
  if (includeContext.value) {
    if (props.existingYaml?.trim()) {
      const sanitized = sanitizeComposeYamlForAi(props.existingYaml)
      // Never fall back to raw draft YAML when it cannot be parsed and scrubbed.
      if (sanitized) payload.existing_yaml = redactDiagnosticText(sanitized)
    }
    const env = props.existingEnv?.trim() ? stripDotEnvValues(props.existingEnv) : ''
    if (env) payload.existing_env = env
  }
  return payload
}

function describeError(error: unknown): string {
  if (isUnauthorizedError(error)) return t('compose.aiGenerateFailed')
  const raw = error instanceof Error ? error.message.trim() : ''
  if (raw === 'agent is disabled') return t('agent.disabledHint')
  if (raw === 'agent config is incomplete') return t('agent.incompleteHint')
  if (raw === 'request timed out' || raw === 'request cancelled') {
    return t('compose.aiGenerateFailed')
  }
  return raw || t('compose.aiGenerateFailed')
}

async function handleSubmit() {
  if (!canSubmit.value) return
  cancelGeneration()
  const version = runVersion
  const current = new AbortController()
  controller = current
  generating.value = true
  errorMessage.value = ''

  try {
    const result = await generateComposeConfig(buildPayload(), current.signal)
    if (version !== runVersion || current.signal.aborted) return
    controller = null
    generating.value = false
    emit('apply', {
      yaml: result.yaml ?? '',
      env: result.env ?? '',
      summary: result.summary ?? '',
    })
    emit('update:open', false)
  } catch (error) {
    if (version !== runVersion || current.signal.aborted || isAbortError(error)) return
    controller = null
    generating.value = false
    errorMessage.value = describeError(error)
  }
}

watch(
  () => props.open,
  (open) => {
    if (open) resetForm()
    else cancelGeneration()
  },
  { immediate: true },
)

onUnmounted(cancelGeneration)
</script>

<template>
  <Dialog :open="open" @update:open="handleOpenChange">
    <DialogContent class="sm:max-w-[540px]">
      <DialogHeader>
        <DialogTitle class="flex items-center gap-2">
          <Sparkles class="size-4 text-primary" />
          <span>{{ t('compose.aiGenerateTitle') }}</span>
        </DialogTitle>
        <DialogDescription>{{ t('compose.aiGenerateDesc') }}</DialogDescription>
      </DialogHeader>

      <form class="space-y-4" @submit.prevent="handleSubmit">
        <div class="space-y-2">
          <div class="flex flex-wrap gap-1.5">
            <Button
              v-for="preset in PROMPT_PRESETS"
              :key="preset.key"
              type="button"
              variant="outline"
              size="sm"
              class="h-7 px-2 text-xs"
              :data-testid="`compose-ai-preset-${preset.key}`"
              :disabled="generating"
              @click="choosePreset(preset.labelKey)"
            >
              {{ t(preset.labelKey) }}
            </Button>
          </div>
          <Textarea
            v-model="prompt"
            data-testid="compose-ai-prompt"
            :aria-label="t('compose.aiGenerateTitle')"
            :placeholder="t('compose.aiGeneratePlaceholder')"
            :disabled="generating"
            rows="5"
            class="min-h-[120px]"
          />
        </div>

        <div class="flex items-start gap-2">
          <Checkbox
            id="compose-ai-include-context"
            v-model="includeContext"
            data-testid="compose-ai-include-context"
            :disabled="generating || !hasExistingDraft"
          />
          <Label for="compose-ai-include-context" class="text-xs leading-4 font-normal">
            {{ t('compose.aiGenerateIncludeContext') }}
          </Label>
        </div>

        <p
          v-if="errorMessage"
          role="alert"
          data-testid="compose-ai-error"
          class="rounded-md border border-destructive/40 bg-destructive/10 px-3 py-2 text-xs text-destructive"
        >
          {{ errorMessage }}
        </p>

        <DialogFooter class="gap-2">
          <Button
            type="button"
            variant="outline"
            @click="handleOpenChange(false)"
          >
            {{ t('common.cancel') }}
          </Button>
          <Button type="submit" :disabled="!canSubmit" data-testid="compose-ai-submit">
            <Loader2 v-if="generating" class="animate-spin" />
            <Sparkles v-else class="size-3.5" />
            {{ generating ? t('compose.aiGenerating') : t('compose.aiGenerateAction') }}
          </Button>
        </DialogFooter>
      </form>
    </DialogContent>
  </Dialog>
</template>
