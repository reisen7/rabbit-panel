<script setup lang="ts">
import { computed } from 'vue'
import { useI18n } from '@/composables/useI18n'
import type { BatchItemResult, BatchReport, BatchSkipReason } from '../batch'
import { Badge } from '@/components/ui/badge'
import { Button } from '@/components/ui/button'
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from '@/components/ui/dialog'
import {
  Table,
  TableBody,
  TableCell,
  TableHead,
  TableHeader,
  TableRow,
} from '@/components/ui/table'

const { t } = useI18n()

const props = defineProps<{
  visible: boolean
  report: BatchReport | null
}>()

const emit = defineEmits<{
  'update:visible': [value: boolean]
}>()

const open = computed({
  get: () => props.visible,
  set: (val: boolean) => emit('update:visible', val),
})

const detailRows = computed(() => {
  if (!props.report) return []
  const nonSuccess = props.report.results.filter((item) => item.status !== 'success')
  return nonSuccess.length > 0 ? nonSuccess : props.report.results
})

function skipReasonText(reason: BatchSkipReason): string {
  switch (reason) {
    case 'protected':
      return t('container.batch.protected')
    case 'notApplicable':
      return t('container.batch.notApplicable')
    case 'identityChanged':
      return t('container.batch.identityChanged')
    case 'busy':
      return t('container.batch.busy')
    case 'unavailable':
      return t('container.batch.nodeUnavailable')
    case 'unauthorized':
      return 'HTTP 401'
  }
}

function rowStatusLabel(item: BatchItemResult): string {
  switch (item.status) {
    case 'success':
      return t('container.batch.statusSucceeded')
    case 'failed':
      return t('container.batch.statusFailed')
    case 'skipped':
      return t('container.batch.statusSkipped')
    case 'unconfirmed':
      return t('container.batch.statusUnconfirmed')
  }
}

function rowStatusVariant(item: BatchItemResult): 'success' | 'destructive' | 'warning' | 'secondary' {
  switch (item.status) {
    case 'success':
      return 'success'
    case 'failed':
      return 'destructive'
    case 'unconfirmed':
      return 'warning'
    case 'skipped':
      return 'secondary'
  }
}

function rowReason(item: BatchItemResult): string {
  if (item.status === 'success') return '-'
  if (item.status === 'skipped') return skipReasonText(item.reason)
  return item.reason || t('container.batch.unconfirmed')
}
</script>

<template>
  <Dialog v-model:open="open">
    <DialogContent class="sm:max-w-[720px] max-h-[85dvh] flex flex-col" data-testid="batch-results-dialog">
      <DialogHeader>
        <DialogTitle>{{ t('container.batch.details') }}</DialogTitle>
        <DialogDescription v-if="report">
          {{
            t('container.batch.summaryPartial', {
              total: report.total,
              succeeded: report.succeeded,
              failed: report.failed + report.unconfirmed,
              skipped: report.skipped,
            })
          }}
        </DialogDescription>
      </DialogHeader>

      <div class="flex-1 min-h-0 overflow-auto rounded-md border">
        <Table>
          <TableHeader>
            <TableRow>
              <TableHead>{{ t('container.batch.columnNode') }}</TableHead>
              <TableHead>{{ t('container.batch.columnContainer') }}</TableHead>
              <TableHead>{{ t('container.batch.columnResult') }}</TableHead>
              <TableHead>{{ t('container.batch.columnReason') }}</TableHead>
            </TableRow>
          </TableHeader>
          <TableBody>
            <TableRow v-for="item in detailRows" :key="item.target.key">
              <TableCell class="font-mono text-xs">{{ item.target.nodeName || t('node.master') }}</TableCell>
              <TableCell class="font-medium text-xs">{{ item.target.name || item.target.rowId }}</TableCell>
              <TableCell>
                <Badge :variant="rowStatusVariant(item)" class="text-[11px]">
                  {{ rowStatusLabel(item) }}
                </Badge>
              </TableCell>
              <TableCell class="text-xs text-muted-foreground whitespace-normal break-words">
                {{ rowReason(item) }}
              </TableCell>
            </TableRow>
          </TableBody>
        </Table>
      </div>

      <DialogFooter>
        <Button variant="outline" @click="open = false">{{ t('container.batch.closeDetails') }}</Button>
      </DialogFooter>
    </DialogContent>
  </Dialog>
</template>
