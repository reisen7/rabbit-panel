<script setup lang="ts">
import { computed, onUnmounted, ref, watch } from 'vue'
import { Copy, Loader2, Network, RefreshCw, Search, TriangleAlert } from 'lucide-vue-next'
import { useI18n } from '@/composables/useI18n'
import { useToast } from '@/composables/useToast'
import { copyText } from '@/utils/clipboard'
import { getTargetNodeId } from '@/features/node/targetNode'
import { useNodesStore } from '@/features/node/store'
import { containerApi } from '../api'
import {
  filterPortMappings,
  findNextFreePort,
  findPortConflictKeys,
  portConflictKey,
  summarizePortMap,
  type PortExposureFilter,
} from '../portMap'
import type { ContainerNodeMetadata, PortMapping } from '../types'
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
import {
  Table,
  TableBody,
  TableCell,
  TableHead,
  TableHeader,
  TableRow,
} from '@/components/ui/table'

type PortMapScope = 'current' | 'all'

interface PortLocatePayload {
  nodeId: string
  containerId: string
  containerName: string
  allNodes: boolean
}

const props = withDefaults(defineProps<{
  visible: boolean
  initialScope?: PortMapScope
}>(), {
  initialScope: 'current',
})

const emit = defineEmits<{
  'update:visible': [value: boolean]
  locate: [payload: PortLocatePayload]
}>()

const { t } = useI18n()
const toast = useToast()
const nodesStore = useNodesStore()

const scope = ref<PortMapScope>('current')
const items = ref<PortMapping[]>([])
const nodesMeta = ref<ContainerNodeMetadata[]>([])
const loading = ref(false)
const loadError = ref('')
const hasLoaded = ref(false)
const query = ref('')
const exposure = ref<PortExposureFilter>('all')
const runningOnly = ref(false)
const findPortInput = ref<string | number>('8080')

let abortController: AbortController | null = null
let requestSeq = 0

const dialogVisible = computed({
  get: () => props.visible,
  set: (value: boolean) => {
    if (!value) cancelLoad()
    emit('update:visible', value)
  },
})

const showScopeToggle = computed(() => nodesStore.nodes.length > 1)
const conflictKeys = computed(() => findPortConflictKeys(items.value))
const summary = computed(() => summarizePortMap(items.value))
const filteredItems = computed(() => filterPortMappings(items.value, {
  query: query.value,
  exposure: exposure.value,
  runningOnly: runningOnly.value,
}))
const degradedNodes = computed(() => nodesMeta.value.filter(
  node => node.status !== 'online' || !node.docker_healthy || !!node.error,
))
const hasPartialFailure = computed(
  () => scope.value === 'all' && degradedNodes.value.length > 0,
)
const findPortNumber = computed(() => Number(findPortInput.value))
const findPortInputValid = computed(() => {
  const raw = String(findPortInput.value ?? '').trim()
  if (!/^\d+$/.test(raw)) return false
  const parsed = Number(raw)
  return Number.isInteger(parsed) && parsed >= 1 && parsed <= 65535
})
const portDataReady = computed(() => hasLoaded.value && !loading.value && !loadError.value)
const nextFreePort = computed(() => {
  if (!portDataReady.value) return null
  return findNextFreePort(items.value, findPortNumber.value)
})
const actionsDisabled = computed(() => !portDataReady.value)

function clearLoadedData() {
  items.value = []
  nodesMeta.value = []
  hasLoaded.value = false
  loadError.value = ''
}

function cancelLoad() {
  requestSeq += 1
  abortController?.abort()
  abortController = null
  loading.value = false
}

function authoritativeNodeName(nodeId: string): string {
  const nodeName = nodesStore.getNodeById(nodeId)?.name
  if (nodeName) return nodeName
  const master = nodesStore.nodes.find(node => node.mode === 'master')
  return master?.name || t('node.master')
}

async function load() {
  if (!props.visible) return
  requestSeq += 1
  const seq = requestSeq
  abortController?.abort()
  const controller = new AbortController()
  abortController = controller
  clearLoadedData()
  loading.value = true
  const activeScope = scope.value
  const nodeId = getTargetNodeId()
  const nodeName = activeScope === 'current' ? authoritativeNodeName(nodeId) : ''
  try {
    const response = activeScope === 'all'
      ? await containerApi.allPorts(controller.signal)
      : await containerApi.ports(nodeId, controller.signal)
    if (seq !== requestSeq || controller.signal.aborted) return
    items.value = activeScope === 'current'
      ? response.ports.map(item => ({ ...item, node_id: nodeId, node_name: nodeName }))
      : response.ports
    nodesMeta.value = response.nodes ?? []
    hasLoaded.value = true
  } catch {
    if (seq !== requestSeq || controller.signal.aborted) return
    clearLoadedData()
    loadError.value = t('container.portMap.loadFailed')
  } finally {
    if (seq === requestSeq) {
      loading.value = false
      if (abortController === controller) abortController = null
    }
  }
}

function setScope(next: PortMapScope) {
  if (next === scope.value) return
  scope.value = next
  void load()
}

function resetFilters() {
  query.value = ''
  exposure.value = 'all'
  runningOnly.value = false
  findPortInput.value = '8080'
}

watch(
  () => props.visible,
  (visible) => {
    if (!visible) {
      cancelLoad()
      clearLoadedData()
      return
    }
    scope.value = props.initialScope === 'all' ? 'all' : 'current'
    resetFilters()
    void load()
  },
  { immediate: true },
)

watch(getTargetNodeId, () => {
  if (props.visible && scope.value === 'current') void load()
})

onUnmounted(() => {
  cancelLoad()
})

async function copyFreePort() {
  const port = nextFreePort.value
  if (port === null) return
  const copied = await copyText(String(port))
  if (copied) toast.success(t('container.portMap.copied', { port }))
  else toast.error(t('container.portMap.copyFailed'))
}

function locateContainer(item: PortMapping) {
  if (actionsDisabled.value) return
  emit('locate', {
    nodeId: item.node_id,
    containerId: item.container_id,
    containerName: item.container_name,
    allNodes: scope.value === 'all',
  })
  cancelLoad()
  emit('update:visible', false)
}

function nodeLabel(item: PortMapping): string {
  if (item.node_name) return item.node_name
  const metaName = nodesMeta.value.find(node => node.node_id === item.node_id)?.node_name
  if (metaName) return metaName
  return nodesStore.getNodeById(item.node_id)?.name || item.node_id || t('node.master')
}

function metadataLabel(node: ContainerNodeMetadata): string {
  return node.node_name || node.node_id || t('node.master')
}

function stateVariant(state: string): 'success' | 'destructive' | 'warning' | 'info' {
  switch (state) {
    case 'running':
      return 'success'
    case 'exited':
    case 'dead':
      return 'destructive'
    case 'paused':
      return 'warning'
    default:
      return 'info'
  }
}

function stateLabel(state: string): string {
  switch (state) {
    case 'running':
      return t('container.running')
    case 'exited':
      return t('container.stopped')
    case 'dead':
      return t('container.dead')
    case 'paused':
      return t('container.paused')
    case 'created':
      return t('container.created')
    case 'restarting':
      return t('container.restarting')
    case 'removing':
      return t('container.removing')
    default:
      return state
  }
}
</script>

<template>
  <Dialog v-model:open="dialogVisible">
    <DialogContent class="sm:max-w-5xl max-h-[85vh] flex flex-col">
      <DialogHeader class="shrink-0">
        <DialogTitle class="flex items-center gap-2">
          <Network class="size-4" />
          {{ t('container.portMap.title') }}
        </DialogTitle>
        <DialogDescription>{{ t('container.portMap.description') }}</DialogDescription>
      </DialogHeader>

      <div class="flex flex-wrap items-center justify-between gap-2 shrink-0">
        <div v-if="showScopeToggle" class="flex flex-wrap gap-1 rounded-lg border p-1 w-fit">
          <Button
            size="sm"
            :variant="scope === 'current' ? 'secondary' : 'ghost'"
            :aria-pressed="scope === 'current'"
            data-testid="scope-current"
            @click="setScope('current')"
          >
            {{ t('container.portMap.currentScope') }}
          </Button>
          <Button
            size="sm"
            :variant="scope === 'all' ? 'secondary' : 'ghost'"
            :aria-pressed="scope === 'all'"
            data-testid="scope-all"
            @click="setScope('all')"
          >
            {{ t('container.portMap.allScope') }}
          </Button>
        </div>
        <Button
          variant="outline"
          size="sm"
          :disabled="loading"
          data-testid="refresh-ports"
          @click="load"
        >
          <Loader2 v-if="loading" class="animate-spin" />
          <RefreshCw v-else />
          {{ t('container.portMap.refresh') }}
        </Button>
      </div>

      <div
        v-if="degradedNodes.length"
        role="alert"
        data-testid="node-degradation-alert"
        class="flex gap-2 rounded-md border border-amber-500/30 bg-amber-500/10 p-3 text-sm text-amber-800 dark:text-amber-300 shrink-0"
      >
        <TriangleAlert class="mt-0.5 size-4 shrink-0" />
        <div class="min-w-0 [overflow-wrap:anywhere]">
          <p class="font-medium">{{ t('container.portMap.degradedTitle') }}</p>
          <ul class="mt-1 space-y-1">
            <li v-for="node in degradedNodes" :key="node.node_id || node.node_name">
              <span class="font-medium">{{ metadataLabel(node) }}: </span>
              <span v-if="node.status !== 'online'">{{ t('container.portMap.offline') }}</span>
              <span v-else-if="node.error && node.error !== node.docker_error">
                {{ t('container.portMap.degradedQueryFailed', { error: node.error }) }}
              </span>
              <span v-if="!node.docker_healthy">
                {{ node.status !== 'online' || (node.error && node.error !== node.docker_error) ? ' · ' : '' }}{{ t('container.portMap.dockerUnavailable') }}{{ node.docker_error ? `: ${node.docker_error}` : '' }}
              </span>
            </li>
          </ul>
        </div>
      </div>

      <div class="flex flex-wrap items-center gap-2 shrink-0">
        <Badge variant="outline" data-testid="summary-total">
          {{ t('container.portMap.summaryTotal', { count: summary.total }) }}
        </Badge>
        <Badge
          :variant="summary.publicCount > 0 ? 'warning' : 'outline'"
          data-testid="summary-public"
        >
          {{ t('container.portMap.summaryPublic', { count: summary.publicCount }) }}
        </Badge>
        <Badge
          :variant="summary.conflictCount > 0 ? 'destructive' : 'outline'"
          data-testid="summary-conflict"
        >
          {{ t('container.portMap.summaryConflicts', { count: summary.conflictCount }) }}
        </Badge>
      </div>

      <div class="flex flex-wrap items-center gap-2 rounded-md border bg-muted/30 p-2 shrink-0">
        <span class="text-xs font-medium text-muted-foreground">
          {{ t('container.portMap.findFreePort') }}
        </span>
        <Input
          v-model="findPortInput"
          type="number"
          min="1"
          max="65535"
          inputmode="numeric"
          class="h-8 w-24 bg-background font-mono"
          :aria-label="t('container.portMap.findPortAria')"
          data-testid="find-port-input"
        />
        <Badge
          v-if="findPortInputValid && nextFreePort !== null"
          variant="success"
          class="font-mono"
          data-testid="next-free-port"
        >
          {{ t('container.portMap.nextFreePort', { port: nextFreePort }) }}
        </Badge>
        <Badge v-else-if="findPortInputValid && portDataReady" variant="destructive" data-testid="next-free-port">
          {{ t('container.portMap.noFreePort') }}
        </Badge>
        <Badge v-else-if="!findPortInputValid" variant="warning" data-testid="next-free-port">
          {{ t('container.portMap.invalidStartPort') }}
        </Badge>
        <Button
          variant="outline"
          size="sm"
          :disabled="nextFreePort === null || actionsDisabled"
          data-testid="copy-free-port"
          @click="copyFreePort"
        >
          <Copy />
          {{ t('container.portMap.copyPort') }}
        </Button>
        <span
          v-if="hasPartialFailure"
          class="text-xs text-amber-700 dark:text-amber-400"
          data-testid="partial-port-warning"
        >
          {{ t('container.portMap.partialWarning') }}
        </span>
      </div>

      <div class="flex flex-col gap-2 sm:flex-row sm:items-center shrink-0">
        <div class="relative w-full sm:w-64">
          <Search class="absolute left-3 top-1/2 -translate-y-1/2 size-4 text-muted-foreground pointer-events-none" />
          <Input
            v-model="query"
            :placeholder="t('container.portMap.searchPlaceholder')"
            class="pl-9 bg-background"
            data-testid="port-search-input"
          />
        </div>
        <div class="flex flex-wrap gap-1 rounded-lg border p-1 w-fit">
          <Button
            size="sm"
            :variant="exposure === 'all' ? 'secondary' : 'ghost'"
            :aria-pressed="exposure === 'all'"
            data-testid="exposure-all"
            @click="exposure = 'all'"
          >
            {{ t('container.portMap.exposureAll') }}
          </Button>
          <Button
            size="sm"
            :variant="exposure === 'public' ? 'secondary' : 'ghost'"
            :aria-pressed="exposure === 'public'"
            data-testid="exposure-public"
            @click="exposure = 'public'"
          >
            {{ t('container.portMap.exposurePublic') }}
          </Button>
          <Button
            size="sm"
            :variant="exposure === 'local' ? 'secondary' : 'ghost'"
            :aria-pressed="exposure === 'local'"
            data-testid="exposure-local"
            @click="exposure = 'local'"
          >
            {{ t('container.portMap.exposureLocal') }}
          </Button>
        </div>
        <Button
          size="sm"
          :variant="runningOnly ? 'secondary' : 'outline'"
          :aria-pressed="runningOnly"
          data-testid="running-only-toggle"
          @click="runningOnly = !runningOnly"
        >
          {{ t('container.portMap.runningOnly') }}
        </Button>
      </div>

      <div class="flex-1 min-h-0 overflow-auto rounded-md border" data-testid="portmap-table">
        <Table>
          <TableHeader>
            <TableRow>
              <TableHead class="sticky top-0 z-10 bg-card">{{ t('container.portMap.columnHostPort') }}</TableHead>
              <TableHead class="sticky top-0 z-10 bg-card">{{ t('container.portMap.columnBindIp') }}</TableHead>
              <TableHead class="sticky top-0 z-10 bg-card">{{ t('container.portMap.columnProtocol') }}</TableHead>
              <TableHead class="sticky top-0 z-10 bg-card">{{ t('container.portMap.columnContainerPort') }}</TableHead>
              <TableHead class="sticky top-0 z-10 bg-card">{{ t('container.portMap.columnContainer') }}</TableHead>
              <TableHead v-if="scope === 'all'" class="sticky top-0 z-10 bg-card">
                {{ t('container.portMap.columnNode') }}
              </TableHead>
            </TableRow>
          </TableHeader>
          <TableBody>
            <TableRow v-if="loadError">
              <TableCell :colspan="scope === 'all' ? 6 : 5" class="h-16 text-center text-destructive">
                {{ loadError }}
              </TableCell>
            </TableRow>
            <TableRow v-else-if="loading && filteredItems.length === 0">
              <TableCell :colspan="scope === 'all' ? 6 : 5" class="h-16 text-center text-muted-foreground">
                <span class="inline-flex items-center gap-2">
                  <Loader2 class="size-4 animate-spin" />
                  {{ t('container.portMap.loading') }}
                </span>
              </TableCell>
            </TableRow>
            <TableRow v-else-if="filteredItems.length === 0">
              <TableCell :colspan="scope === 'all' ? 6 : 5" class="h-16 text-center text-muted-foreground">
                {{ items.length === 0 ? t('container.portMap.empty') : t('container.portMap.noMatch') }}
              </TableCell>
            </TableRow>
            <TableRow v-for="item in filteredItems" :key="`${item.node_id}|${item.container_id}|${item.host_ip}|${item.host_port}|${item.container_port}|${item.protocol}`" data-testid="port-row">
              <TableCell>
                <div class="flex items-center gap-1.5">
                  <span class="font-mono font-semibold">{{ item.host_port }}</span>
                  <Badge
                    v-if="conflictKeys.has(portConflictKey(item))"
                    variant="destructive"
                    class="px-1.5 py-0 text-[10px]"
                    :title="t('container.portMap.conflictTitle')"
                    data-testid="port-conflict-badge"
                  >
                    {{ t('container.portMap.conflictBadge') }}
                  </Badge>
                </div>
              </TableCell>
              <TableCell>
                <div class="flex items-center gap-1.5">
                  <span class="font-mono text-xs">{{ item.host_ip || '0.0.0.0' }}</span>
                  <Badge
                    v-if="item.public"
                    variant="warning"
                    class="px-1.5 py-0 text-[10px]"
                    data-testid="port-public-badge"
                  >
                    {{ t('container.portMap.publicBadge') }}
                  </Badge>
                </div>
              </TableCell>
              <TableCell>
                <Badge variant="outline" class="font-mono text-[10px] uppercase">
                  {{ item.protocol.toUpperCase() }}
                </Badge>
              </TableCell>
              <TableCell>
                <span class="font-mono text-xs">{{ item.container_port }}</span>
              </TableCell>
              <TableCell>
                <div class="flex items-center gap-1.5">
                  <Button
                    variant="link"
                    size="sm"
                    class="h-auto p-0 font-medium"
                    :disabled="actionsDisabled"
                    data-testid="locate-container"
                    @click="locateContainer(item)"
                  >
                    {{ item.container_name || item.container_id }}
                  </Button>
                  <Badge :variant="stateVariant(item.container_state)" class="px-1.5 py-0 text-[10px]">
                    {{ stateLabel(item.container_state) }}
                  </Badge>
                </div>
              </TableCell>
              <TableCell v-if="scope === 'all'">
                <span class="text-xs">{{ nodeLabel(item) }}</span>
              </TableCell>
            </TableRow>
          </TableBody>
        </Table>
      </div>
    </DialogContent>
  </Dialog>
</template>
