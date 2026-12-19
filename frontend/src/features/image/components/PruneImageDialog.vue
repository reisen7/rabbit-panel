<script setup lang="ts">
import { computed, ref } from 'vue'
import { AlertTriangle, Loader2 } from 'lucide-vue-next'
import { Button } from '@/components/ui/button'
import { Checkbox } from '@/components/ui/checkbox'
import { Label } from '@/components/ui/label'
import {
  Dialog, DialogContent, DialogDescription, DialogFooter, DialogHeader, DialogTitle,
} from '@/components/ui/dialog'
import { useI18n } from '@/composables/useI18n'
import type { ImagePrunePreview, ImagePruneRequest } from '../types'

const props = defineProps<{
  nodeName: string
  preview: ImagePrunePreview
  busy: boolean
}>()
const emit = defineEmits<{
  cancel: []
  confirm: [scope: ImagePruneRequest]
}>()
const { t } = useI18n()
const includeUnusedId = 'prune-image-include-unused'
const includeUnused = ref(false)
const unusedTaggedCount = computed(() => props.preview.unusedTaggedImages.length)
const estimate = computed(() =>
  props.preview.danglingCount + (includeUnused.value ? unusedTaggedCount.value : 0)
)

function confirm() {
  if (props.busy || !estimate.value) return
  emit('confirm', { includeUnused: includeUnused.value && unusedTaggedCount.value > 0 })
}
</script>

<template>
  <Dialog :open="true" @update:open="open => { if (!open && !busy) emit('cancel') }">
    <DialogContent class="sm:max-w-[470px] max-h-[90vh] overflow-y-auto" :show-close-button="!busy">
      <DialogHeader>
        <DialogTitle>{{ t('image.pruneTitle') }}</DialogTitle>
        <DialogDescription class="break-words">
          {{ t('image.pruneScope', { node: nodeName }) }}
        </DialogDescription>
      </DialogHeader>
      <dl class="divide-y rounded-lg border text-sm">
        <div class="flex justify-between gap-3 px-4 py-3">
          <dt>{{ t('image.danglingImages') }}</dt>
          <dd class="font-semibold tabular-nums">{{ preview.danglingCount }}</dd>
        </div>
        <div class="flex justify-between gap-3 px-4 py-3">
          <dt>{{ t('image.unusedTaggedImages') }}</dt>
          <dd class="font-semibold tabular-nums">{{ unusedTaggedCount }}</dd>
        </div>
      </dl>
      <div v-if="unusedTaggedCount" class="space-y-2">
        <div class="flex items-center gap-2">
          <Checkbox :id="includeUnusedId" v-model="includeUnused" :disabled="busy" />
          <Label :for="includeUnusedId" class="text-sm font-medium cursor-pointer">
            {{ t('image.includeUnused') }}
          </Label>
        </div>
        <ul v-if="includeUnused" class="max-h-32 overflow-auto rounded-md bg-muted p-3 text-xs font-mono space-y-1">
          <li v-for="name in preview.unusedTaggedImages" :key="name" class="break-all">{{ name }}</li>
        </ul>
      </div>
      <p class="flex gap-2 rounded-md bg-amber-500/10 p-3 text-sm text-amber-800 dark:text-amber-400">
        <AlertTriangle class="mt-0.5 size-4 shrink-0" />
        <span class="space-y-1">
          <span class="block">{{ t('image.pruneWarning') }}</span>
          <span v-if="includeUnused && unusedTaggedCount > 0" class="block">{{ t('image.pruneMultiTagWarning') }}</span>
        </span>
      </p>
      <p class="font-medium text-sm">{{ t('image.pruneEstimate', { count: estimate }) }}</p>
      <DialogFooter>
        <Button variant="outline" :disabled="busy" @click="emit('cancel')">{{ t('common.cancel') }}</Button>
        <Button variant="destructive" :disabled="busy || !estimate" @click="confirm">
          <Loader2 v-if="busy" class="animate-spin" />
          {{ busy ? t('image.pruning') : t('image.pruneAction') }}
        </Button>
      </DialogFooter>
    </DialogContent>
  </Dialog>
</template>
