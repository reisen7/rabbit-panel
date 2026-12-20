<script setup lang="ts">
import { getTargetNodeId } from '@/features/node/targetNode'
import { ref, onMounted, watch } from 'vue'
import { RefreshCw, Search, Trash2, Plus } from 'lucide-vue-next'
import { useVolumeStore, type SortField } from './store'
import { useI18n } from '@/composables/useI18n'
import { useToast } from '@/composables/useToast'
import { reportPruneError } from '@/features/node/pruneError'
import { useConfirm } from '@/composables/useConfirm'
import { useNodesStore } from '@/features/node/store'
import { formatBytes } from '@/utils/format'
import PruneVolumeDialog from './components/PruneVolumeDialog.vue'
import type { VolumePruneRequest } from './types'
import CreateVolumeDialog from './components/CreateVolumeDialog.vue'
import DataPagination from '@/components/common/DataPagination.vue'
import LoadingOverlay from '@/components/common/LoadingOverlay.vue'
import SortableTableHead from '@/components/common/SortableTableHead.vue'
import { Badge } from '@/components/ui/badge'
import { Button } from '@/components/ui/button'
import { Input } from '@/components/ui/input'
import {
  Table,
  TableBody,
  TableCell,
  TableHead,
  TableHeader,
  TableRow,
} from '@/components/ui/table'
import {
  Tooltip,
  TooltipContent,
  TooltipTrigger,
} from '@/components/ui/tooltip'

const { t } = useI18n()
const volumeStore = useVolumeStore()
const nodes = useNodesStore()
const toast = useToast()
const { confirm } = useConfirm()

const searchInput = ref('')
const currentPageValue = ref(volumeStore.currentPage)
const pageSizeValue = ref(volumeStore.pageSize)
const showCreateDialog = ref(false)
const pruneTarget = ref<{ id: string; name: string } | null>(null)

watch(() => volumeStore.searchQuery, (val) => { searchInput.value = val })
watch(() => volumeStore.currentPage, (val) => { currentPageValue.value = val })
watch(() => volumeStore.pageSize, (val) => { pageSizeValue.value = val })

function formatDate(dateStr: string): string {
  if (!dateStr) return '-'
  const date = new Date(dateStr)
  return date.toLocaleString()
}

function handleSearch(value: string) {
  volumeStore.setSearch(value)
}

function handleSortChange(prop: string, order: 'ascending' | 'descending') {
  if (prop && order) {
    const field = prop as SortField
    volumeStore.sortField = field
    volumeStore.sortOrder = order === 'ascending' ? 'asc' : 'desc'
  }
}

function handlePageChange(page: number) {
  volumeStore.setPage(page)
}

function handlePageSizeChange(size: number) {
  volumeStore.setPageSize(size)
}

async function handleRefresh() {
  await volumeStore.fetchVolumes()
}

async function confirmRemove(name: string) {
  const node = getTargetNodeId()
  const ok = await confirm({
    title: t('common.confirm'),
    description: t('volumes.confirmRemove'),
    confirmText: t('common.confirm'),
    cancelText: t('common.cancel'),
    destructive: true,
  })
  if (!ok || node !== getTargetNodeId()) return
  await handleRemove(name)
}

async function handleRemove(name: string) {
  try {
    await volumeStore.removeVolume(name)
    toast.success(t('volumes.removeSuccess'))
  } catch {
    // Error is handled by request interceptor
  }
}

async function confirmPrune() {
  if (volumeStore.loading || volumeStore.pruning) return
  const id = nodes.currentNodeId
  await volumeStore.fetchVolumes()
  if (id !== nodes.currentNodeId || volumeStore.loading || volumeStore.error) return
  if (!volumeStore.unusedCount) {
    toast.info(t('volumes.pruneEmpty'))
    return
  }
  pruneTarget.value = { id, name: nodes.getNodeById(id)?.name || id || t('node.master') }
}

async function handlePrune(scope: VolumePruneRequest) {
  const target = pruneTarget.value
  if (!target || target.id !== nodes.currentNodeId || volumeStore.pruning) return
  const workerName = nodes.isMasterNode ? null : target.name
  try {
    const result = await volumeStore.pruneVolumes(scope)
    if (!result || target !== pruneTarget.value) return
    const count = result.volumesDeleted.length
    if (count === 0) {
      toast.info(t('volumes.pruneEmpty'))
      return
    }
    const size = formatBytes(result.spaceReclaimed)
    toast.success(t('volumes.pruneSuccess', { count, size }))
  } catch (error) {
    reportPruneError(error, workerName)
  } finally {
    if (target === pruneTarget.value) pruneTarget.value = null
  }
}

function handleVolumeCreated() {
  volumeStore.fetchVolumes()
}

// MainLayout 负责切换节点后刷新列表；切换时立即废弃旧确认。
watch(() => nodes.currentNodeId, () => {
  pruneTarget.value = null
  showCreateDialog.value = false
}, { flush: 'sync' })

onMounted(() => {
  volumeStore.fetchVolumes()
})
</script>

<template>
  <div class="space-y-5">
    <!-- Header -->
    <div class="flex flex-col sm:flex-row sm:items-center justify-between gap-3">
      <h2 class="text-xl font-semibold tracking-tight">{{ t('volumes.title') }}</h2>
      <div class="flex flex-wrap items-center gap-2">
        <Button @click="showCreateDialog = true">
          <Plus />
          {{ t('volumes.create') }}
        </Button>
        <Button
          variant="outline"
          class="text-amber-700 dark:text-amber-400"
          :disabled="volumeStore.unusedCount === 0 || volumeStore.loading || volumeStore.pruning"
          @click="confirmPrune"
        >
          <Trash2 />
          {{ t('volumes.prune') }} ({{ volumeStore.unusedCount }})
        </Button>
        <Button variant="outline" :disabled="volumeStore.loading" @click="handleRefresh">
          <RefreshCw :class="{ 'animate-spin': volumeStore.loading }" />
          {{ t('common.refresh') }}
        </Button>
      </div>
    </div>

    <!-- Search bar -->
    <div class="flex flex-col sm:flex-row gap-3">
      <div class="relative w-full sm:w-[300px]">
        <Search class="absolute left-3 top-1/2 -translate-y-1/2 size-4 text-muted-foreground pointer-events-none" />
        <Input
          v-model="searchInput"
          :placeholder="t('common.search')"
          class="pl-9 bg-background"
          @input="handleSearch(searchInput)"
        />
      </div>
    </div>

    <!-- Volume table -->
    <div class="relative rounded-lg border bg-card shadow-2xs overflow-hidden">
      <LoadingOverlay :loading="volumeStore.loading && volumeStore.paginatedVolumes.length === 0" />
      <Table>
        <TableHeader>
          <TableRow>
            <SortableTableHead
              prop="name"
              :sort-field="volumeStore.sortField"
              :sort-order="volumeStore.sortOrder"
              @sort="handleSortChange"
            >
              {{ t('volumes.name') }}
            </SortableTableHead>
            <SortableTableHead
              prop="driver"
              :sort-field="volumeStore.sortField"
              :sort-order="volumeStore.sortOrder"
              @sort="handleSortChange"
            >
              {{ t('volumes.driver') }}
            </SortableTableHead>
            <TableHead class="max-[1199px]:hidden">{{ t('volumes.mountpoint') }}</TableHead>
            <TableHead class="max-[991px]:hidden">{{ t('volumes.usedBy') }}</TableHead>
            <SortableTableHead
              prop="created"
              :sort-field="volumeStore.sortField"
              :sort-order="volumeStore.sortOrder"
              class="max-[767px]:hidden"
              @sort="handleSortChange"
            >
              {{ t('common.createdAt') }}
            </SortableTableHead>
            <TableHead class="text-center">{{ t('common.usage') }}</TableHead>
            <TableHead class="text-right">{{ t('common.actions') }}</TableHead>
          </TableRow>
        </TableHeader>
        <TableBody>
          <TableRow v-if="volumeStore.paginatedVolumes.length === 0">
            <TableCell colspan="7" class="h-24 text-center text-muted-foreground">
              <span v-if="!volumeStore.loading">{{ t('common.none') }}</span>
            </TableCell>
          </TableRow>
          <TableRow v-for="row in volumeStore.paginatedVolumes" :key="row.name">
            <TableCell>
              <span class="block max-w-[190px] xl:max-w-[240px] truncate font-mono text-xs font-medium" :title="row.name">{{ row.name }}</span>
            </TableCell>
            <TableCell>
              <Badge variant="secondary">{{ row.driver }}</Badge>
            </TableCell>
            <TableCell class="max-[1199px]:hidden">
              <span class="block max-w-[200px] xl:max-w-[260px] truncate font-mono text-xs text-muted-foreground" :title="row.mountpoint">{{ row.mountpoint }}</span>
            </TableCell>
            <TableCell class="max-[991px]:hidden">
              <Tooltip v-if="row.containers && row.containers.length > 0">
                <TooltipTrigger as-child>
                  <span>
                    <Badge variant="success">
                      {{ row.containers.length }} {{ t('volumes.containers') }}
                    </Badge>
                  </span>
                </TooltipTrigger>
                <TooltipContent>{{ row.containers.join(', ') }}</TooltipContent>
              </Tooltip>
              <Badge v-else variant="info">
                {{ t('volumes.unused') }}
              </Badge>
            </TableCell>
            <TableCell class="max-[767px]:hidden text-xs text-muted-foreground tabular-nums">
              {{ formatDate(row.created) }}
            </TableCell>
            <TableCell class="text-center">
              <Tooltip v-if="row.containers && row.containers.length > 0">
                <TooltipTrigger as-child>
                  <span>
                    <Badge variant="success">{{ t('common.inUse') }}</Badge>
                  </span>
                </TooltipTrigger>
                <TooltipContent>{{ row.containers.join(', ') }}</TooltipContent>
              </Tooltip>
              <Badge v-else variant="info">{{ t('common.unused') }}</Badge>
            </TableCell>
            <TableCell class="text-right">
              <Button
                v-if="!row.containers || row.containers.length === 0"
                variant="ghost"
                size="sm"
                class="text-destructive hover:text-destructive"
                @click="confirmRemove(row.name)"
              >
                <Trash2 />
                {{ t('common.delete') }}
              </Button>
              <Tooltip v-else>
                <TooltipTrigger as-child>
                  <span>
                    <Button variant="ghost" size="sm" disabled>
                      <Trash2 />
                      {{ t('common.delete') }}
                    </Button>
                  </span>
                </TooltipTrigger>
                <TooltipContent>{{ t('volumes.inUse') }}</TooltipContent>
              </Tooltip>
            </TableCell>
          </TableRow>
        </TableBody>
      </Table>
    </div>

    <!-- Pagination -->
    <div class="flex justify-center md:justify-end">
      <DataPagination
        v-model:current-page="currentPageValue"
        v-model:page-size="pageSizeValue"
        :total="volumeStore.totalVolumes"
        @current-change="handlePageChange"
        @size-change="handlePageSizeChange"
      />
    </div>

    <PruneVolumeDialog
      v-if="pruneTarget"
      :node-name="pruneTarget.name"
      :preview="volumeStore.prunePreview"
      :busy="volumeStore.pruning"
      @cancel="pruneTarget = null"
      @confirm="handlePrune"
    />
    <CreateVolumeDialog v-model:visible="showCreateDialog" @created="handleVolumeCreated" />
  </div>
</template>
