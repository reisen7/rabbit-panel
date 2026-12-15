<script setup lang="ts">
import { AlertTriangle, Loader2 } from 'lucide-vue-next'
import { useI18n } from '@/composables/useI18n'
import type { planChanges } from '@/utils/containerConfig'
import { Button } from '@/components/ui/button'
import { Dialog, DialogContent, DialogDescription, DialogHeader, DialogTitle } from '@/components/ui/dialog'

defineProps<{
  plan: ReturnType<typeof planChanges>
  running: boolean
  saving: boolean
}>()
const visible = defineModel<boolean>('visible', { required: true })
defineEmits<{ confirm: [] }>()
const { t } = useI18n()
</script>

<template>
  <Dialog :open="visible" @update:open="value => { if (!saving) visible = value }">
    <DialogContent class="flex max-h-[88dvh] flex-col sm:max-w-xl" :show-close-button="!saving">
      <DialogHeader>
        <DialogTitle>{{ t('config.review') }}</DialogTitle>
        <DialogDescription>{{ t(plan.recreate ? 'config.rebuild' : 'config.live') }}</DialogDescription>
      </DialogHeader>
      <div class="min-h-0 overflow-y-auto text-sm">
        <div v-if="plan.recreate" class="mb-3 flex gap-2 rounded-md border border-amber-500/30 bg-amber-500/10 p-3 text-amber-800 dark:text-amber-300">
          <AlertTriangle class="mt-0.5 size-4 shrink-0" />
          <div>{{ t(running ? 'config.downtime' : 'config.keepStopped') }} {{ t('config.loss') }}</div>
        </div>
        <div class="grid grid-cols-2 gap-3 px-2 text-xs text-muted-foreground">
          <span>{{ t('config.before') }}</span><span>{{ t('config.after') }}</span>
        </div>
        <div v-for="row in plan.rows" :key="row.key" class="border-b p-2">
          <p class="mb-1 font-medium">{{ t(row.label) }}<span v-if="row.key === 'env'" class="ml-2 text-xs text-muted-foreground">{{ t('config.envChanges') }}</span></p>
          <div class="grid grid-cols-2 gap-3 whitespace-pre-wrap font-mono text-xs [overflow-wrap:anywhere]">
            <span class="text-muted-foreground">{{ row.before || '—' }}</span>
            <span>{{ row.after || '—' }}</span>
          </div>
        </div>
      </div>
      <div class="flex justify-end gap-2">
        <Button variant="outline" :disabled="saving" @click="visible = false">{{ t('common.cancel') }}</Button>
        <Button :variant="plan.recreate ? 'destructive' : 'default'" :disabled="saving || plan.blocked" @click="$emit('confirm')">
          <Loader2 v-if="saving" class="animate-spin" />
          {{ t(saving ? 'config.saving' : plan.recreate ? 'config.confirm' : 'common.save') }}
        </Button>
      </div>
    </DialogContent>
  </Dialog>
</template>
