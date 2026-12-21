<script setup lang="ts">
import { ref, shallowRef, computed, watch, onBeforeUnmount } from 'vue'
import { isAxiosError } from 'axios'
import { Loader2, TriangleAlert } from 'lucide-vue-next'
import { useI18n } from '@/composables/useI18n'
import { useToast } from '@/composables/useToast'
import { getTargetNodeId } from '@/features/node/targetNode'
import { getErrorMessage, handleUnauthorized } from '@/utils/request'
import { containerApi } from '../api'
import { Alert, AlertDescription } from '@/components/ui/alert'
import { Button } from '@/components/ui/button'
import {
  Dialog,
  DialogContent,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from '@/components/ui/dialog'
import { Textarea } from '@/components/ui/textarea'

const props = defineProps<{
  visible: boolean
  containerId: string
  filePath: string
  fileName: string
  nodeId?: string
}>()

const emit = defineEmits<{
  'update:visible': [value: boolean]
  saved: []
}>()

const { t } = useI18n()
const toast = useToast()

const dialogVisible = computed({
  get: () => props.visible,
  set: (value) => emit('update:visible', value),
})

const content = ref('')
const loading = ref(false)
const saving = ref(false)
const truncated = ref(false)
const binary = ref(false)
const loadedTarget = shallowRef<FileTarget | null>(null)
const targetNodeId = computed(() => props.nodeId ?? getTargetNodeId())
let requestSeq = 0

type FileTarget = { nodeId: string; containerId: string; filePath: string }
const LEGACY_READ_LIMIT_BYTES = 1024 * 1024

function isCurrentRequest(seq: number, target: FileTarget): boolean {
  return seq === requestSeq && props.visible
    && target.nodeId === targetNodeId.value
    && target.containerId === props.containerId
    && target.filePath === props.filePath
}

async function loadContent(seq: number, target: FileTarget) {
  try {
    const result = await containerApi.fileRead(target.containerId, target.filePath, target.nodeId)
    if (!isCurrentRequest(seq, target)) return

    // Older Workers capped the response without indicating whether it was complete.
    truncated.value = result.truncated
      ?? (new TextEncoder().encode(result.content).length >= LEGACY_READ_LIMIT_BYTES)
    binary.value = result.binary === true
    content.value = result.content
    loadedTarget.value = target
  } catch (error) {
    if (!isCurrentRequest(seq, target)) return

    if (isAxiosError(error) && error.response?.status === 401) {
      handleUnauthorized()
    } else {
      const message = isAxiosError(error) ? getErrorMessage(error.response?.data) : null
      toast.error(message || t('file.readError'))
    }
    dialogVisible.value = false
  } finally {
    if (isCurrentRequest(seq, target)) loading.value = false
  }
}

async function handleSave() {
  const saveSeq = requestSeq
  const target = loadedTarget.value
  if (!target || truncated.value || binary.value || saving.value || !isCurrentRequest(saveSeq, target)) return

  saving.value = true
  try {
    await containerApi.fileWrite(target.containerId, target.filePath, content.value, target.nodeId)
    if (!isCurrentRequest(saveSeq, target)) return

    toast.success(t('file.saveSuccess'))
    emit('saved')
    dialogVisible.value = false
  } catch {
    // Error handled by interceptor
  } finally {
    if (saveSeq === requestSeq) saving.value = false
  }
}

watch(
  [() => props.visible, () => props.containerId, () => props.filePath, targetNodeId],
  ([visible, containerId, filePath, nodeId]) => {
    const seq = ++requestSeq
    content.value = ''
    truncated.value = false
    binary.value = false
    saving.value = false
    loadedTarget.value = null
    loading.value = visible && !!containerId && !!filePath
    if (loading.value) void loadContent(seq, { nodeId, containerId, filePath })
  },
  { immediate: true },
)

onBeforeUnmount(() => { requestSeq++ })
</script>

<template>
  <Dialog v-model:open="dialogVisible">
    <DialogContent class="sm:max-w-[75vw] max-w-[1000px] max-h-[90vh] flex flex-col" @interact-outside.prevent>
      <DialogHeader>
        <DialogTitle>{{ t('file.edit') + ' - ' + fileName }}</DialogTitle>
      </DialogHeader>

      <div class="min-h-[420px] flex-1 flex flex-col">
        <Alert v-if="binary || truncated" variant="warning" class="mb-3">
          <TriangleAlert />
          <AlertDescription>{{ t(binary ? 'file.binaryReadOnly' : 'file.readOnlyPreview') }}</AlertDescription>
        </Alert>

        <div
          v-if="loading"
          class="flex-1 flex flex-col items-center justify-center gap-2 text-muted-foreground"
        >
          <Loader2 class="size-7 animate-spin" />
          <p class="text-sm">{{ t('common.loading') }}</p>
        </div>

        <Textarea
          v-else
          v-model="content"
          rows="20"
          :readonly="binary || truncated || !loadedTarget"
          :placeholder="t('file.fileContent')"
          class="flex-1 min-h-[420px] font-mono text-[13px] leading-relaxed resize-y"
        />
      </div>

      <DialogFooter class="gap-2">
        <Button variant="outline" @click="dialogVisible = false">{{ t('common.cancel') }}</Button>
        <Button :disabled="saving || !loadedTarget || binary || truncated" @click="handleSave">
          <Loader2 v-if="saving" class="animate-spin" />
          {{ saving ? t('file.saving') : t('common.save') }}
        </Button>
      </DialogFooter>
    </DialogContent>
  </Dialog>
</template>
