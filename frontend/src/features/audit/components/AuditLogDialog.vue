<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { ClipboardList, RefreshCw, Search, Trash2 } from 'lucide-vue-next'
import { useI18n } from '@/composables/useI18n'
import { useToast } from '@/composables/useToast'
import { useConfirm } from '@/composables/useConfirm'
import { auditApi, type AuditLogRecord } from '../api'
import { Badge } from '@/components/ui/badge'
import { Button } from '@/components/ui/button'
import { Input } from '@/components/ui/input'
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from '@/components/ui/dialog'
import {
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from '@/components/ui/select'
import {
  Table,
  TableBody,
  TableCell,
  TableHead,
  TableHeader,
  TableRow,
} from '@/components/ui/table'

const { t } = useI18n()
const toast = useToast()
const { confirm } = useConfirm()

const props = defineProps<{
  modelValue: boolean
}>()

const emit = defineEmits<{
  'update:modelValue': [value: boolean]
}>()

const open = computed({
  get: () => props.modelValue,
  set: (val: boolean) => emit('update:modelValue', val),
})

const loading = ref(false)
const clearing = ref(false)
const records = ref<AuditLogRecord[]>([])
const resourceFilter = ref('all')
const statusFilter = ref('all')
const searchQuery = ref('')

const resourceOptions = [
  'all',
  'container',
  'compose',
  'image',
  'network',
  'volume',
  'schedule',
  'node',
  'ssh',
  'agent',
  'docker',
  'update',
  'notify',
  'auth',
] as const

function formatTime(raw: string): string {
  if (!raw) return '-'
  const d = new Date(raw)
  if (Number.isNaN(d.getTime())) return raw
  const pad = (n: number) => String(n).padStart(2, '0')
  return `${d.getFullYear()}-${pad(d.getMonth() + 1)}-${pad(d.getDate())} ${pad(d.getHours())}:${pad(d.getMinutes())}:${pad(d.getSeconds())}`
}

async function loadLogs() {
  loading.value = true
  try {
    records.value = await auditApi.list({
      limit: 150,
      resource: resourceFilter.value,
      status: statusFilter.value,
      q: searchQuery.value,
    })
  } catch {
    toast.error(t('audit.loadFailed'))
  } finally {
    loading.value = false
  }
}

async function handleClear() {
  const ok = await confirm({
    title: t('common.warning'),
    description: t('audit.clearConfirm'),
    confirmText: t('common.confirm'),
    cancelText: t('common.cancel'),
    destructive: true,
  })
  if (!ok) return
  clearing.value = true
  try {
    await auditApi.clear()
    records.value = []
    toast.success(t('audit.cleared'))
  } catch {
    toast.error(t('audit.clearFailed'))
  } finally {
    clearing.value = false
  }
}

watch(open, (visible) => {
  if (visible) void loadLogs()
})

watch([resourceFilter, statusFilter], () => {
  if (open.value) void loadLogs()
})
</script>

<template>
  <Dialog v-model:open="open">
    <DialogContent class="sm:max-w-[900px] max-h-[85dvh] flex flex-col" data-testid="audit-log-dialog">
      <DialogHeader>
        <DialogTitle class="flex items-center gap-2">
          <ClipboardList class="size-4 text-primary" />
          {{ t('audit.title') }}
        </DialogTitle>
        <DialogDescription>{{ t('audit.subtitle') }}</DialogDescription>
      </DialogHeader>

      <div class="flex flex-wrap items-center gap-2">
        <div class="relative flex-1 min-w-[180px]">
          <Search class="absolute left-2.5 top-1/2 -translate-y-1/2 size-4 text-muted-foreground pointer-events-none" />
          <Input
            v-model="searchQuery"
            :placeholder="t('audit.searchPlaceholder')"
            class="pl-8 h-8"
            @keydown.enter="loadLogs"
          />
        </div>

        <Select v-model="resourceFilter">
          <SelectTrigger class="w-[140px] h-8">
            <SelectValue />
          </SelectTrigger>
          <SelectContent>
            <SelectItem v-for="res in resourceOptions" :key="res" :value="res">
              {{ res === 'all' ? t('audit.allResources') : res }}
            </SelectItem>
          </SelectContent>
        </Select>

        <Select v-model="statusFilter">
          <SelectTrigger class="w-[120px] h-8">
            <SelectValue />
          </SelectTrigger>
          <SelectContent>
            <SelectItem value="all">{{ t('audit.allStatuses') }}</SelectItem>
            <SelectItem value="success">{{ t('audit.statusSuccess') }}</SelectItem>
            <SelectItem value="failed">{{ t('audit.statusFailed') }}</SelectItem>
          </SelectContent>
        </Select>

        <Button variant="outline" size="sm" :disabled="loading" @click="loadLogs">
          <RefreshCw class="size-3.5" :class="{ 'animate-spin': loading }" />
          {{ t('common.refresh') }}
        </Button>

        <Button
          v-if="records.length > 0"
          variant="outline"
          size="sm"
          class="text-destructive hover:text-destructive"
          :disabled="loading || clearing"
          data-testid="clear-audit-logs"
          @click="handleClear"
        >
          <Trash2 class="size-3.5" />
          {{ t('audit.clear') }}
        </Button>
      </div>

      <div class="flex-1 min-h-0 overflow-auto rounded-md border">
        <Table>
          <TableHeader>
            <TableRow>
              <TableHead class="w-[155px]">{{ t('common.time') }}</TableHead>
              <TableHead class="w-[90px]">{{ t('audit.actor') }}</TableHead>
              <TableHead class="w-[95px]">{{ t('audit.node') }}</TableHead>
              <TableHead class="w-[110px]">{{ t('audit.resource') }}</TableHead>
              <TableHead>{{ t('audit.action') }}</TableHead>
              <TableHead class="w-[90px]">{{ t('common.status') }}</TableHead>
            </TableRow>
          </TableHeader>
          <TableBody>
            <TableRow v-if="!loading && records.length === 0">
              <TableCell colspan="6" class="h-24 text-center text-xs text-muted-foreground">
                {{ t('audit.empty') }}
              </TableCell>
            </TableRow>
            <TableRow v-for="rec in records" :key="rec.id">
              <TableCell class="font-mono text-xs tabular-nums text-muted-foreground">
                {{ formatTime(rec.created_at) }}
              </TableCell>
              <TableCell class="text-xs font-medium">{{ rec.actor || '-' }}</TableCell>
              <TableCell class="font-mono text-xs">{{ rec.node_id || t('node.master') }}</TableCell>
              <TableCell class="text-xs">
                <Badge variant="outline" class="font-mono text-[11px]">{{ rec.resource }}</Badge>
              </TableCell>
              <TableCell class="text-xs max-w-[260px]">
                <div class="font-mono truncate" :title="rec.detail || rec.action">
                  {{ rec.action }}<span v-if="rec.target" class="text-muted-foreground"> · {{ rec.target }}</span>
                </div>
              </TableCell>
              <TableCell>
                <Badge :variant="rec.status === 'success' ? 'success' : 'destructive'" class="text-[11px]">
                  {{ rec.status === 'success' ? t('audit.statusSuccess') : t('audit.statusFailed') }}
                </Badge>
              </TableCell>
            </TableRow>
          </TableBody>
        </Table>
      </div>

      <DialogFooter>
        <Button variant="outline" @click="open = false">{{ t('common.close') }}</Button>
      </DialogFooter>
    </DialogContent>
  </Dialog>
</template>
