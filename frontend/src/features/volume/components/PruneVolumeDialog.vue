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
import type { VolumePrunePreview, VolumePruneRequest } from '../types'

const props = defineProps<{
  nodeName: string
  preview: VolumePrunePreview
  busy: boolean
}>()
const emit = defineEmits<{
  cancel: []
  confirm: [scope: VolumePruneRequest]
}>()
const { t } = useI18n()
const includeNamedId = 'prune-volume-include-named'
const includeNamed = ref(false)
const namedCount = computed(() => props.preview.namedVolumes.length)
const estimate = computed(() =>
  props.preview.anonymousCount + (includeNamed.value ? namedCount.value : 0)
)

function confirm() {
  if (props.busy || !estimate.value) return
  emit('confirm', { includeNamed: includeNamed.value && namedCount.value > 0 })
}
</script>

<template>
  <Dialog :open="true" @update:open="open => { if (!open && !busy) emit('cancel') }">
    <DialogContent class="sm:max-w-[470px] max-h-[90vh] overflow-y-auto" :show-close-button="!busy">
      <DialogHeader>
        <DialogTitle>{{ t('volumes.pruneTitle') }}</DialogTitle>
        <DialogDescription class="break-words">
          {{ t('volumes.pruneScope', { node: nodeName }) }}
        </DialogDescription>
      </DialogHeader>
      <dl class="divide-y rounded-lg border text-sm">
        <div class="flex justify-between gap-3 px-4 py-3">
          <dt>{{ t('volumes.anonymousVolumes') }}</dt>
          <dd class="font-semibold tabular-nums">{{ preview.anonymousCount }}</dd>
        </div>
        <div class="flex justify-between gap-3 px-4 py-3">
          <dt>{{ t('volumes.namedVolumes') }}</dt>
          <dd class="font-semibold tabular-nums">{{ namedCount }}</dd>
        </div>
      </dl>
      <div v-if="namedCount" class="space-y-2">
        <div class="flex items-center gap-2">
          <Checkbox :id="includeNamedId" v-model="includeNamed" :disabled="busy" />
          <Label :for="includeNamedId" class="text-sm font-medium cursor-pointer">
            {{ t('volumes.includeNamed') }}
          </Label>
        </div>
        <ul v-if="includeNamed" class="max-h-32 overflow-auto rounded-md bg-muted p-3 text-xs font-mono space-y-1">
          <li v-for="name in preview.namedVolumes" :key="name" class="break-all">{{ name }}</li>
        </ul>
      </div>
      <p class="flex gap-2 rounded-md bg-amber-500/10 p-3 text-sm text-amber-800 dark:text-amber-400">
        <AlertTriangle class="mt-0.5 size-4 shrink-0" />
        {{ t('volumes.pruneWarning') }}
      </p>
      <p class="font-medium text-sm">{{ t('volumes.pruneEstimate', { count: estimate }) }}</p>
      <DialogFooter>
        <Button variant="outline" :disabled="busy" @click="emit('cancel')">{{ t('common.cancel') }}</Button>
        <Button variant="destructive" :disabled="busy || !estimate" @click="confirm">
          <Loader2 v-if="busy" class="animate-spin" />
          {{ busy ? t('volumes.pruning') : t('volumes.pruneAction') }}
        </Button>
      </DialogFooter>
    </DialogContent>
  </Dialog>
</template>
