<script setup lang="ts">
import { computed, onBeforeUnmount, ref, watch } from 'vue'
import { Loader2 } from 'lucide-vue-next'
import { useI18n } from '@/composables/useI18n'
import { formatBytes } from '@/utils/format'
import { Badge } from '@/components/ui/badge'
import { Button } from '@/components/ui/button'
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogHeader,
  DialogTitle,
} from '@/components/ui/dialog'
import { Input } from '@/components/ui/input'
import { Tabs, TabsContent, TabsList, TabsTrigger } from '@/components/ui/tabs'
import { imageApi } from '../api'
import type { ImageDetail } from '../types'

interface KeyValueEntry {
  key: string
  value: string
}

const props = defineProps<{
  visible: boolean
  imageId: string
  imageName: string
}>()
const emit = defineEmits<{ 'update:visible': [value: boolean] }>()
const { t } = useI18n()

const detail = ref<ImageDetail | null>(null)
const loading = ref(false)
const error = ref(false)
const activeTab = ref('overview')
const filterQuery = ref('')
let controller: AbortController | null = null
let generation = 0

function abortRequest() {
  controller?.abort()
  controller = null
  loading.value = false
}

async function loadDetail() {
  if (!props.visible || !props.imageId) return
  abortRequest()
  const current = ++generation
  const ctrl = new AbortController()
  controller = ctrl
  loading.value = true
  error.value = false
  try {
    const data = await imageApi.inspect(props.imageId, ctrl.signal)
    if (current !== generation) return
    detail.value = data
  } catch {
    if (current !== generation || ctrl.signal.aborted) return
    detail.value = null
    error.value = true
  } finally {
    if (current === generation) {
      loading.value = false
      if (controller === ctrl) controller = null
    }
  }
}

function retry() {
  detail.value = null
  error.value = false
  void loadDetail()
}

watch(() => [props.visible, props.imageId] as const, ([visible, id], _, onCleanup) => {
  abortRequest()
  generation++
  onCleanup(() => {
    generation++
    abortRequest()
  })
  if (!visible || !id) return
  activeTab.value = 'overview'
  detail.value = null
  error.value = false
  filterQuery.value = ''
  void loadDetail()
}, { immediate: true })

onBeforeUnmount(() => {
  generation++
  abortRequest()
})

const maxLayerSize = computed(() =>
  detail.value?.layers.reduce((max, layer) => Math.max(max, layer.size > 0 ? layer.size : 0), 0) ?? 0
)

const envEntries = computed<KeyValueEntry[]>(() =>
  (detail.value?.env ?? []).map((entry) => {
    const index = entry.indexOf('=')
    return index === -1
      ? { key: entry, value: '' }
      : { key: entry.slice(0, index), value: entry.slice(index + 1) }
  })
)

const labelEntries = computed<KeyValueEntry[]>(() =>
  Object.entries(detail.value?.labels ?? {}).map(([key, value]) => ({ key, value }))
)

const normalizedQuery = computed(() => filterQuery.value.trim().toLowerCase())

function matchesFilter(entry: KeyValueEntry): boolean {
  if (!normalizedQuery.value) return true
  return entry.key.toLowerCase().includes(normalizedQuery.value)
    || entry.value.toLowerCase().includes(normalizedQuery.value)
}

const filteredEnv = computed(() => envEntries.value.filter(matchesFilter))
const filteredLabels = computed(() => labelEntries.value.filter(matchesFilter))

function formatCreated(value: string): string {
  if (!value) return '—'
  const date = new Date(value)
  return Number.isNaN(date.getTime()) ? value : date.toLocaleString()
}

function formatArgs(values: string[] | null | undefined): string {
  return values && values.length ? values.join(' ') : '—'
}

function layerBarWidth(size: number): string {
  if (size <= 0 || maxLayerSize.value <= 0) return '0%'
  return `${Math.max(2, Math.round((size / maxLayerSize.value) * 100))}%`
}
</script>

<template>
  <Dialog :open="visible" @update:open="value => { if (!value) emit('update:visible', false) }">
    <DialogContent class="flex h-[min(680px,90dvh)] flex-col gap-0 overflow-hidden p-0 sm:max-w-[820px]">
      <DialogHeader class="px-5 pt-5 pb-3 text-left">
        <DialogTitle class="truncate pr-10">{{ t('image.detailTitle') }} · {{ imageName }}</DialogTitle>
        <DialogDescription class="break-all font-mono text-xs">{{ imageId }}</DialogDescription>
      </DialogHeader>

      <div v-if="loading" class="flex flex-1 items-center justify-center text-muted-foreground">
        <Loader2 class="size-5 animate-spin" />
      </div>
      <div v-else-if="error" class="flex flex-1 flex-col items-center justify-center gap-3 p-6 text-center text-sm text-muted-foreground">
        <p>{{ t('image.detailLoadFailed') }}</p>
        <Button variant="outline" size="sm" @click="retry">{{ t('imageSearch.retry') }}</Button>
      </div>
      <Tabs v-else-if="detail" v-model="activeTab" class="min-h-0 flex-1 gap-0">
        <div class="mx-5 overflow-x-auto">
          <TabsList class="min-w-full">
            <TabsTrigger value="overview">{{ t('image.tabOverview') }}</TabsTrigger>
            <TabsTrigger value="layers">{{ t('image.tabLayers') }}</TabsTrigger>
            <TabsTrigger value="envLabels">{{ t('image.tabEnvLabels') }}</TabsTrigger>
          </TabsList>
        </div>
        <div class="min-h-0 flex-1 overflow-y-auto px-5 py-4">
          <TabsContent value="overview">
            <div class="grid gap-x-6 gap-y-4 text-sm sm:grid-cols-2">
              <div>
                <dt>{{ t('image.architecture') }}</dt>
                <dd>{{ [detail.architecture, detail.os].filter(Boolean).join(' / ') || '—' }}</dd>
              </div>
              <div>
                <dt>{{ t('common.size') }}</dt>
                <dd>{{ formatBytes(detail.size) }}</dd>
              </div>
              <div>
                <dt>{{ t('image.created') }}</dt>
                <dd>{{ formatCreated(detail.created) }}</dd>
              </div>
              <div>
                <dt>{{ t('image.dockerVersion') }}</dt>
                <dd>{{ detail.dockerVersion || '—' }}</dd>
              </div>
              <div>
                <dt>{{ t('image.author') }}</dt>
                <dd>{{ detail.author || '—' }}</dd>
              </div>
              <div>
                <dt>{{ t('image.workingDir') }}</dt>
                <dd class="font-mono">{{ detail.workingDir || '—' }}</dd>
              </div>
              <div>
                <dt>{{ t('image.user') }}</dt>
                <dd>{{ detail.user || '—' }}</dd>
              </div>
              <div>
                <dt>{{ t('image.entrypoint') }}</dt>
                <dd class="font-mono break-all">{{ formatArgs(detail.entrypoint) }}</dd>
              </div>
              <div class="sm:col-span-2">
                <dt>{{ t('image.cmd') }}</dt>
                <dd class="font-mono break-all">{{ formatArgs(detail.cmd) }}</dd>
              </div>
              <div>
                <dt>{{ t('image.exposedPorts') }}</dt>
                <dd>
                  <div v-if="detail.exposedPorts.length" class="flex flex-wrap gap-1.5">
                    <Badge v-for="port in detail.exposedPorts" :key="port" variant="secondary">{{ port }}</Badge>
                  </div>
                  <span v-else>—</span>
                </dd>
              </div>
              <div>
                <dt>{{ t('image.volumes') }}</dt>
                <dd>
                  <div v-if="detail.volumes.length" class="flex flex-wrap gap-1.5">
                    <Badge v-for="volume in detail.volumes" :key="volume" variant="secondary">{{ volume }}</Badge>
                  </div>
                  <span v-else>—</span>
                </dd>
              </div>
              <div>
                <dt>{{ t('image.repoTags') }}</dt>
                <dd>
                  <ul v-if="detail.repoTags.length" class="space-y-1 font-mono text-xs">
                    <li v-for="tag in detail.repoTags" :key="tag" class="break-all">{{ tag }}</li>
                  </ul>
                  <span v-else>—</span>
                </dd>
              </div>
              <div>
                <dt>{{ t('image.repoDigests') }}</dt>
                <dd>
                  <ul v-if="detail.repoDigests.length" class="space-y-1 font-mono text-xs">
                    <li v-for="digest in detail.repoDigests" :key="digest" class="break-all">{{ digest }}</li>
                  </ul>
                  <span v-else>—</span>
                </dd>
              </div>
            </div>
          </TabsContent>

          <TabsContent value="layers">
            <div v-if="detail.layers.length === 0" class="py-8 text-center text-sm text-muted-foreground">
              {{ t('image.noLayers') }}
            </div>
            <div v-else class="space-y-2">
              <div
                v-for="(layer, index) in detail.layers"
                :key="`${index}-${layer.id}`"
                class="rounded-md border px-3 py-2.5"
              >
                <div class="flex items-start gap-3">
                  <span class="mt-0.5 w-8 shrink-0 text-right font-mono text-xs tabular-nums text-muted-foreground">
                    #{{ index + 1 }}
                  </span>
                  <div class="min-w-0 flex-1 space-y-1">
                    <p class="break-all font-mono text-xs">{{ layer.createdBy || '—' }}</p>
                    <p v-if="layer.comment" class="break-all text-xs text-muted-foreground">{{ layer.comment }}</p>
                  </div>
                  <div class="w-40 shrink-0 space-y-1.5 text-right">
                    <div class="flex items-center justify-end gap-2">
                      <Badge v-if="layer.emptyLayer" variant="info">{{ t('image.emptyLayer') }}</Badge>
                      <span class="text-xs tabular-nums">{{ formatBytes(layer.size) }}</span>
                    </div>
                    <div class="h-1 w-full overflow-hidden rounded-full bg-muted">
                      <div class="h-full rounded-full bg-primary/50" :style="{ width: layerBarWidth(layer.size) }" />
                    </div>
                  </div>
                </div>
              </div>
            </div>
          </TabsContent>

          <TabsContent value="envLabels">
            <div class="space-y-5">
              <Input
                v-model="filterQuery"
                class="bg-background"
                :placeholder="t('image.filterEnvLabels')"
                :aria-label="t('image.filterEnvLabels')"
              />

              <section class="space-y-2">
                <h3 class="text-sm font-medium">{{ t('image.envVars') }}</h3>
                <dl v-if="filteredEnv.length" class="divide-y rounded-md border text-sm">
                  <div v-for="(entry, index) in filteredEnv" :key="`${index}-${entry.key}`" class="grid grid-cols-[minmax(0,1fr)_minmax(0,2fr)] gap-3 px-3 py-2">
                    <dt class="break-all font-mono text-xs font-medium">{{ entry.key }}</dt>
                    <dd class="break-all font-mono text-xs text-muted-foreground">{{ entry.value || '—' }}</dd>
                  </div>
                </dl>
                <p v-else class="rounded-md border px-3 py-3 text-center text-xs text-muted-foreground">
                  {{ t('common.none') }}
                </p>
              </section>

              <section class="space-y-2">
                <h3 class="text-sm font-medium">{{ t('image.labels') }}</h3>
                <dl v-if="filteredLabels.length" class="divide-y rounded-md border text-sm">
                  <div v-for="entry in filteredLabels" :key="entry.key" class="grid grid-cols-[minmax(0,1fr)_minmax(0,2fr)] gap-3 px-3 py-2">
                    <dt class="break-all font-mono text-xs font-medium">{{ entry.key }}</dt>
                    <dd class="break-all font-mono text-xs text-muted-foreground">{{ entry.value || '—' }}</dd>
                  </div>
                </dl>
                <p v-else class="rounded-md border px-3 py-3 text-center text-xs text-muted-foreground">
                  {{ t('common.none') }}
                </p>
              </section>
            </div>
          </TabsContent>
        </div>
      </Tabs>
    </DialogContent>
  </Dialog>
</template>

<style scoped>
@reference "../../../styles/index.css";
dt { @apply text-xs font-normal leading-relaxed text-muted-foreground; }
dd { @apply mt-1 break-all; }
</style>
