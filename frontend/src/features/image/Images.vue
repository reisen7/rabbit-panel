<script setup lang="ts">
import { ref, onMounted, watch } from 'vue'
import { RefreshCw, Search, Trash2, Box, Play, Download, Upload, Loader2, Info } from 'lucide-vue-next'
import { useImageStore, type SortField } from './store'
import { useI18n } from '@/composables/useI18n'
import { useToast } from '@/composables/useToast'
import { reportPruneError } from '@/features/node/pruneError'
import { useConfirm } from '@/composables/useConfirm'
import { getTargetNodeId } from '@/features/node/targetNode'
import { useNodesStore } from '@/features/node/store'
import { formatBytes } from '@/utils/format'
import type { ImagePruneRequest } from './types'
import BuildImageDialog from './components/BuildImageDialog.vue'
import PruneImageDialog from './components/PruneImageDialog.vue'
import ImageDetailDialog from './components/ImageDetailDialog.vue'
import CreateContainerDialog from '@/features/container/components/CreateContainerDialog.vue'
import { runnableImageRef } from './imageRun'
import { imageApi } from './api'
import DataPagination from '@/components/common/DataPagination.vue'
import LoadingOverlay from '@/components/common/LoadingOverlay.vue'
import SortableTableHead from '@/components/common/SortableTableHead.vue'
import { Badge } from '@/components/ui/badge'
import { Button } from '@/components/ui/button'
import { FilePicker, Input } from '@/components/ui/input'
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
const imageStore = useImageStore()
const nodes = useNodesStore()
const toast = useToast()
const { confirm } = useConfirm()

const currentPageValue = ref(imageStore.currentPage)
const pageSizeValue = ref(imageStore.pageSize)
const showBuildDialog = ref(false)
const showRunDialog = ref(false)
const runImage = ref('')
const pruneTarget = ref<{ id: string; name: string } | null>(null)
const inspectTarget = ref<{ id: string; name: string } | null>(null)
const importPicker = ref<InstanceType<typeof FilePicker>>()
const importing = ref(false)
const exportingId = ref<string | null>(null)

watch(() => imageStore.currentPage, (val) => { currentPageValue.value = val })
watch(() => imageStore.pageSize, (val) => { pageSizeValue.value = val })

function handleSortChange(prop: string, order: 'ascending' | 'descending') {
  if (prop && order) {
    const field = prop as SortField
    imageStore.sortField = field
    imageStore.sortOrder = order === 'ascending' ? 'asc' : 'desc'
  }
}

function handlePageChange(page: number) {
  imageStore.setPage(page)
}

function handlePageSizeChange(size: number) {
  imageStore.setPageSize(size)
}

async function handleRefresh() {
  await imageStore.fetchImages(true)
}

async function confirmRemoveImage(id: string) {
  const node = getTargetNodeId()
  const ok = await confirm({
    title: t('common.confirm'),
    description: t('image.confirmRemove'),
    confirmText: t('common.confirm'),
    cancelText: t('common.cancel'),
    destructive: true,
  })
  if (!ok || node !== getTargetNodeId()) return
  await handleRemoveImage(id)
}

async function handleRemoveImage(id: string) {
  try {
    await imageStore.removeImage(id)
    toast.success(t('image.removeSuccess'))
  } catch {
    // Error is handled by request interceptor
  }
}

function handleImageBuilt() {
  imageStore.fetchImages(true)
}

function errorStatus(error: unknown): number | undefined {
  if (!error || typeof error !== 'object') return undefined
  const status = (error as { response?: { status?: unknown } }).response?.status
  return typeof status === 'number' ? status : undefined
}

function errorDetail(error: unknown): string | null {
  if (!error || typeof error !== 'object') return null
  const data = (error as { response?: { data?: unknown } }).response?.data
  if (typeof data === 'string' && data.trim()) return data.trim()
  if (data && typeof data === 'object') {
    const record = data as Record<string, unknown>
    if (typeof record.error === 'string' && record.error.trim()) return record.error.trim()
    if (typeof record.message === 'string' && record.message.trim()) return record.message.trim()
  }
  if (error instanceof Error && error.message && !/^Request failed with status code\b/.test(error.message)) {
    return error.message
  }
  return null
}

let importTarget: string | undefined
// Invalidate even if the picker stays open through an A → Master → A round trip.
watch(getTargetNodeId, () => { importTarget = undefined }, { flush: 'sync' })

function openImportPicker() {
  if (importing.value) return
  importTarget = getTargetNodeId()
  importPicker.value?.open()
}

async function handleImportFile(file: File) {
  if (importing.value) return
  const node = importTarget
  importTarget = undefined
  if (node === undefined || node !== getTargetNodeId()) {
    toast.warning(t('image.importNodeChanged'))
    return
  }
  importing.value = true
  try {
    const { messages } = await imageApi.importImage(file, undefined, node)
    if (node === getTargetNodeId()) void imageStore.fetchImages(true)
    toast.success(messages[0]
      ? t('image.importSuccessDetail', { detail: messages[0] })
      : t('image.importSuccess'))
  } catch (error) {
    const status = errorStatus(error)
    if (status === 401) return
    if (status === 413) {
      toast.error(t('image.importFileTooLarge'))
      return
    }
    toast.error(errorDetail(error) || t('image.importFailed'))
  } finally {
    importing.value = false
  }
}

function downloadArchive(blob: Blob, filename: string) {
  const url = URL.createObjectURL(blob)
  try {
    const anchor = document.createElement('a')
    anchor.href = url
    anchor.download = filename
    document.body.appendChild(anchor)
    anchor.click()
    anchor.remove()
  } finally {
    URL.revokeObjectURL(url)
  }
}

async function handleExportImage(row: { id: string; name: string; tag: string }) {
  if (exportingId.value === row.id) return
  const id = runnableImageRef(row) || row.id
  const name = row.name && row.name !== '<none>' ? `${row.name}:${row.tag}` : row.id
  exportingId.value = row.id
  try {
    const { blob, filename } = await imageApi.exportImage(id, name)
    downloadArchive(blob, filename)
    toast.success(t('image.exportSuccess'))
  } catch (error) {
    if (errorStatus(error) !== 401) {
      toast.error(errorDetail(error) || t('image.exportFailed'))
    }
  } finally {
    if (exportingId.value === row.id) exportingId.value = null
  }
}

function handleRunImage(row: { id: string; name: string; tag: string }) {
  runImage.value = runnableImageRef(row)
  showRunDialog.value = true
}

function handleInspectImage(row: { id: string; name: string; tag: string }) {
  const name = row.name && row.name !== '<none>' ? `${row.name}:${row.tag}` : row.id
  inspectTarget.value = { id: row.id, name }
}

// Usage 计数会随容器创建变化，创建成功后刷新列表
function handleContainerCreated() {
  imageStore.fetchImages(true)
}

async function openPruneDialog() {
  if (imageStore.loading || imageStore.pruning) return
  const id = getTargetNodeId()
  await imageStore.fetchImages(true)
  if (id !== getTargetNodeId() || imageStore.loading || imageStore.error) return
  if (!imageStore.unusedCount) {
    toast.info(t('image.pruneEmpty'))
    return
  }
  pruneTarget.value = { id, name: nodes.getNodeById(id)?.name || id || t('node.master') }
}

async function handlePrune(scope: ImagePruneRequest) {
  const target = pruneTarget.value
  if (!target || target.id !== getTargetNodeId() || imageStore.pruning) return
  try {
    const result = await imageStore.pruneImages(scope)
    if (!result || target !== pruneTarget.value) return
    const count = result.imagesDeleted.length
    if (count === 0) {
      toast.info(t('image.pruneEmpty'))
      return
    }
    toast.success(t('image.pruneSuccess', { count, size: formatBytes(result.spaceReclaimed) }))
  } catch (error) {
    reportPruneError(error, target.id ? target.name : null)
  } finally {
    if (target === pruneTarget.value) pruneTarget.value = null
  }
}

watch(getTargetNodeId, () => {
  showBuildDialog.value = false
  pruneTarget.value = null
  inspectTarget.value = null
  void imageStore.fetchImages()
})

onMounted(() => {
  imageStore.fetchImages()
})
</script>

<template>
  <div class="space-y-5">
    <!-- Header -->
    <div class="flex flex-col sm:flex-row sm:items-center justify-between gap-3">
      <h2 class="text-xl font-semibold tracking-tight">{{ t('image.title') }}</h2>
      <div class="flex flex-wrap items-center gap-2">
        <Button @click="showBuildDialog = true">
          <Box />
          {{ t('image.build') }}
        </Button>
        <Button variant="outline" :disabled="importing" @click="openImportPicker">
          <Loader2 v-if="importing" class="animate-spin" />
          <Upload v-else />
          {{ importing ? t('image.importing') : t('image.import') }}
        </Button>
        <FilePicker ref="importPicker" accept=".tar,.tar.gz,.tgz" @select="handleImportFile" />
        <Button
          variant="outline"
          class="text-amber-700 dark:text-amber-400"
          :disabled="imageStore.unusedCount === 0 || imageStore.loading || imageStore.pruning"
          @click="openPruneDialog"
        >
          <Trash2 />
          {{ t('image.prune') }} ({{ imageStore.unusedCount }})
        </Button>
        <Button variant="outline" :disabled="imageStore.loading" @click="handleRefresh">
          <RefreshCw :class="{ 'animate-spin': imageStore.loading }" />
          {{ t('common.refresh') }}
        </Button>
      </div>
    </div>

    <!-- Search bar -->
    <div class="flex flex-col sm:flex-row gap-3">
      <div class="relative w-full sm:w-[300px]">
        <Search class="absolute left-3 top-1/2 -translate-y-1/2 size-4 text-muted-foreground pointer-events-none" />
        <Input
          :model-value="imageStore.searchQuery"
          :placeholder="t('common.search')"
          class="pl-9 bg-background"
          @update:model-value="(value) => imageStore.setSearch(String(value ?? ''))"
        />
      </div>
    </div>

    <!-- Image table -->
    <div class="relative rounded-lg border bg-card shadow-2xs overflow-hidden">
      <LoadingOverlay :loading="imageStore.loading && imageStore.paginatedImages.length === 0" />
      <Table>
        <TableHeader>
          <TableRow>
            <SortableTableHead
              prop="id"
              :sort-field="imageStore.sortField"
              :sort-order="imageStore.sortOrder"
              class="max-[991px]:hidden"
              @sort="handleSortChange"
            >
              {{ t('image.id') }}
            </SortableTableHead>
            <SortableTableHead
              prop="name"
              :sort-field="imageStore.sortField"
              :sort-order="imageStore.sortOrder"
              @sort="handleSortChange"
            >
              {{ t('common.name') }}
            </SortableTableHead>
            <SortableTableHead
              prop="tag"
              :sort-field="imageStore.sortField"
              :sort-order="imageStore.sortOrder"
              @sort="handleSortChange"
            >
              {{ t('image.tag') }}
            </SortableTableHead>
            <SortableTableHead
              prop="size"
              :sort-field="imageStore.sortField"
              :sort-order="imageStore.sortOrder"
              class="max-[767px]:hidden"
              @sort="handleSortChange"
            >
              {{ t('common.size') }}
            </SortableTableHead>
            <SortableTableHead
              prop="created"
              :sort-field="imageStore.sortField"
              :sort-order="imageStore.sortOrder"
              class="max-[1199px]:hidden"
              @sort="handleSortChange"
            >
              {{ t('image.created') }}
            </SortableTableHead>
            <TableHead class="text-center">{{ t('common.usage') }}</TableHead>
            <TableHead class="text-right">{{ t('common.actions') }}</TableHead>
          </TableRow>
        </TableHeader>
        <TableBody>
          <TableRow v-if="imageStore.paginatedImages.length === 0">
            <TableCell colspan="7" class="h-24 text-center text-muted-foreground">
              <span v-if="!imageStore.loading">{{ t('common.none') }}</span>
            </TableCell>
          </TableRow>
          <TableRow v-for="row in imageStore.paginatedImages" :key="row.id">
            <TableCell class="max-[991px]:hidden">
              <span class="font-mono text-xs text-muted-foreground">{{ row.id.substring(0, 12) }}</span>
            </TableCell>
            <TableCell class="font-medium">{{ row.name }}</TableCell>
            <TableCell>
              <Badge variant="secondary">{{ row.tag }}</Badge>
            </TableCell>
            <TableCell class="max-[767px]:hidden tabular-nums text-xs">{{ row.size }}</TableCell>
            <TableCell class="max-[1199px]:hidden text-xs text-muted-foreground">{{ row.created }}</TableCell>
            <TableCell class="text-center">
              <Tooltip v-if="row.used_by && row.used_by.length > 0">
                <TooltipTrigger as-child>
                  <span>
                    <Badge variant="success">{{ t('common.inUseCount', { count: row.used_by_count }) }}</Badge>
                  </span>
                </TooltipTrigger>
                <TooltipContent>{{ row.used_by.join(', ') }}</TooltipContent>
              </Tooltip>
              <Badge v-else variant="info">{{ t('common.unused') }}</Badge>
            </TableCell>
            <TableCell class="text-right">
              <div class="flex justify-end gap-1">
                <Button
                  variant="ghost"
                  size="sm"
                  :title="t('image.runTooltip')"
                  @click="handleRunImage(row)"
                >
                  <Play />
                  {{ t('image.run') }}
                </Button>
                <Tooltip>
                  <TooltipTrigger as-child>
                    <span>
                      <Button
                        variant="ghost"
                        size="icon"
                        :aria-label="t('image.export')"
                        :disabled="exportingId === row.id"
                        @click="handleExportImage(row)"
                      >
                        <Loader2 v-if="exportingId === row.id" class="animate-spin" />
                        <Download v-else />
                      </Button>
                    </span>
                  </TooltipTrigger>
                  <TooltipContent>{{ t('image.export') }}</TooltipContent>
                </Tooltip>
                <Tooltip>
                  <TooltipTrigger as-child>
                    <span>
                      <Button
                        variant="ghost"
                        size="icon"
                        :aria-label="t('image.inspect')"
                        @click="handleInspectImage(row)"
                      >
                        <Info />
                      </Button>
                    </span>
                  </TooltipTrigger>
                  <TooltipContent>{{ t('image.inspect') }}</TooltipContent>
                </Tooltip>
                <Button
                  variant="ghost"
                  size="sm"
                  class="text-destructive hover:text-destructive"
                  @click="confirmRemoveImage(row.id)"
                >
                  <Trash2 />
                  {{ t('common.delete') }}
                </Button>
              </div>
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
        :total="imageStore.totalImages"
        @current-change="handlePageChange"
        @size-change="handlePageSizeChange"
      />
    </div>

    <BuildImageDialog :key="getTargetNodeId()" v-model:visible="showBuildDialog" @built="handleImageBuilt" />
    <PruneImageDialog
      v-if="pruneTarget"
      :node-name="pruneTarget.name"
      :preview="imageStore.prunePreview"
      :busy="imageStore.pruning"
      @cancel="pruneTarget = null"
      @confirm="handlePrune"
    />
    <CreateContainerDialog v-model:visible="showRunDialog" :initial-image="runImage" @created="handleContainerCreated" />
    <ImageDetailDialog
      v-if="inspectTarget"
      :visible="!!inspectTarget"
      :image-id="inspectTarget.id"
      :image-name="inspectTarget.name"
      @update:visible="value => { if (!value) inspectTarget = null }"
    />
  </div>
</template>
