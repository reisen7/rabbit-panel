<script setup lang="ts">
import { computed, onBeforeUnmount, ref, watch } from 'vue'
import { Eye, EyeOff, Loader2, Plus, RefreshCw, Search, Trash2 } from 'lucide-vue-next'
import { useI18n } from '@/composables/useI18n'
import { useConfirm } from '@/composables/useConfirm'
import { useToast } from '@/composables/useToast'
import { containerApi } from '../api'
import type { ContainerConfig, ContainerProcesses, RecreationCheckInput } from '../types'
import { buildSaveRequest, makeDraft, mergeEnv, planChanges, type ConfigDraft } from '../config'
import RecreateContainerDialog from './RecreateContainerDialog.vue'
import { Badge } from '@/components/ui/badge'
import { Button } from '@/components/ui/button'
import { Dialog, DialogContent, DialogDescription, DialogHeader, DialogTitle } from '@/components/ui/dialog'
import { Checkbox } from '@/components/ui/checkbox'
import { EditableSelect, Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from '@/components/ui/select'
import { Input } from '@/components/ui/input'
import { Textarea } from '@/components/ui/textarea'
import { Switch } from '@/components/ui/switch'
import { Tabs, TabsContent, TabsList, TabsTrigger } from '@/components/ui/tabs'
import { Table, TableBody, TableCell, TableHead, TableHeader, TableRow } from '@/components/ui/table'

const props = defineProps<{ visible: boolean; containerId: string; containerName: string; nodeId: string; nodeName?: string }>()
const emit = defineEmits<{ 'update:visible': [value: boolean]; updated: [] }>()
const { t } = useI18n()
const toast = useToast()
const { confirm } = useConfirm()
const tabs = ['config.basicInfo', 'config.network', 'config.storage', 'container.envVars',
  'config.resources', 'config.security', 'config.command', 'config.processes']
const restartPolicies = { no: 'no', always: 'always', 'on-failure': 'onFailure', 'unless-stopped': 'unlessStopped' }
const config = ref<ContainerConfig>()
const draft = ref<ConfigDraft>()
const activeTab = ref('config.basicInfo')
const reviewingChanges = ref(false)
const saving = ref(false)
const importing = ref(false)
const bulk = ref('')
const reveal = ref(false)
const processes = ref<ContainerProcesses | null>(null)
const processesLoading = ref(false)
const processesError = ref<'' | 'notRunning' | 'failed'>('')
const processesFilter = ref('')
let processController: AbortController | null = null
let processGeneration = 0
const plan = computed(() => config.value && draft.value && planChanges(config.value, draft.value))
const shortId = computed(() => props.containerId.slice(0, 12))
const error = computed(() => bulk.value.trim() ? 'importPending' : plan.value?.error)
const changed = computed(() => !!plan.value?.rows.length)
const canSave = computed(() => changed.value && !error.value && !plan.value?.blocked && !saving.value)
const filteredProcesses = computed(() => {
  const rows = processes.value?.processes ?? []
  const query = processesFilter.value.trim().toLowerCase()
  if (!query) return rows
  return rows.filter(row => row.some(cell => String(cell ?? '').toLowerCase().includes(query)))
})

function abortProcessRequest() {
  processController?.abort()
  processController = null
  processGeneration++
  processesLoading.value = false
}

function resetProcesses() {
  abortProcessRequest()
  processes.value = null
  processesError.value = ''
  processesFilter.value = ''
}

function errorStatus(value: unknown): number | undefined {
  if (!value || typeof value !== 'object') return undefined
  const status = (value as { response?: { status?: unknown } }).response?.status
  return typeof status === 'number' ? status : undefined
}

async function loadProcesses() {
  if (!props.visible || !props.containerId || activeTab.value !== 'config.processes') return
  abortProcessRequest()
  const current = ++processGeneration
  const ctrl = new AbortController()
  processController = ctrl
  processesLoading.value = true
  processesError.value = ''
  try {
    const data = await containerApi.processes(props.containerId, props.nodeId, ctrl.signal)
    if (current !== processGeneration) return
    processes.value = {
      titles: Array.isArray(data?.titles) ? data.titles : [],
      processes: Array.isArray(data?.processes) ? data.processes : [],
    }
  } catch (err) {
    if (current !== processGeneration || ctrl.signal.aborted) return
    processes.value = null
    processesError.value = errorStatus(err) === 409 ? 'notRunning' : 'failed'
  } finally {
    if (current === processGeneration) {
      processesLoading.value = false
      if (processController === ctrl) processController = null
    }
  }
}

watch(() => [props.visible, props.containerId, props.nodeId] as const, async ([open, id, nodeId], _, onCleanup) => {
  let stale = false
  onCleanup(() => { stale = true })
  config.value = undefined
  draft.value = undefined
  activeTab.value = 'config.basicInfo'
  reviewingChanges.value = reveal.value = importing.value = false
  bulk.value = ''
  resetProcesses()
  if (!open || !id) return
  try {
    const data = await containerApi.inspect(id, nodeId)
    if (stale) return
    draft.value = makeDraft(data)
    config.value = data
  } catch {
    if (!stale) {
      toast.error(t('config.loadError'))
      emit('update:visible', false)
    }
  }
}, { immediate: true })

watch([activeTab, () => props.visible, () => props.containerId, () => props.nodeId], ([tab, open, id]) => {
  if (tab !== 'config.processes' || !open || !id) {
    abortProcessRequest()
    return
  }
  void loadProcesses()
}, { immediate: true })

onBeforeUnmount(() => { abortProcessRequest() })

async function close() {
  if (saving.value || reviewingChanges.value) return
  if (changed.value || error.value) {
    const current = draft.value
    const discard = await confirm({ description: t('config.discard'), destructive: true })
    if (!discard || current !== draft.value) return
  }
  emit('update:visible', false)
}

function importEnv() {
  if (!draft.value) return
  const merged = mergeEnv(draft.value.env, bulk.value)
  if (!merged) return toast.warning(t('config.invalidImport'))
  draft.value.env = merged
  bulk.value = ''
  importing.value = false
}

function requestSave() {
  if (!canSave.value) return
  if (plan.value?.recreate) {
    reviewingChanges.value = true
    return
  }
  void submitChanges()
}

async function submitChanges(check?: RecreationCheckInput) {
  const original = config.value
  const current = plan.value
  if (!original || !current || !canSave.value) return
  if (current.recreate && !reviewingChanges.value) return
  saving.value = true
  try {
    const result = await containerApi.saveConfig(buildSaveRequest(original, current, check), props.nodeId)
    if (result.warning) toast.warning(result.warning)
    else toast.success(t(result.recreated ? 'config.recreateSuccess' : 'config.updateSuccess'))
    emit('updated')
    if (config.value === original) emit('update:visible', false)
  } catch {
    // The request interceptor displays Docker's error. Keep the draft for correction.
    if (config.value === original) reviewingChanges.value = false
  } finally {
    saving.value = false
  }
}
</script>

<template>
  <Dialog :open="visible" @update:open="value => { if (!value) close() }">
    <DialogContent class="flex h-[min(640px,90dvh)] flex-col gap-0 overflow-hidden p-0 sm:max-w-[780px]" :show-close-button="!saving">
      <DialogHeader class="px-5 pt-5 pb-3 text-left">
        <DialogTitle class="truncate pr-10">
          {{ t('container.config') }} · {{ containerName }}<template v-if="nodeName"> ({{ shortId }})</template>
        </DialogTitle>
        <DialogDescription class="font-mono text-xs">
          <template v-if="nodeName">{{ t('container.targetInfo', { node: nodeName, id: shortId }) }} · </template>
          {{ config ? [config.id, config.platform, config.state].filter(Boolean).join('  /  ') : t('common.loading') }}
        </DialogDescription>
      </DialogHeader>
      <template v-if="config && draft && plan">
        <div v-if="!config.revision || config.isSelf || config.autoRemove || config.labels?.['com.docker.compose.project']"
          class="mx-5 mb-3 rounded-md border border-amber-500/30 bg-amber-500/10 px-3 py-2 text-xs leading-relaxed text-amber-800 dark:text-amber-300">
          <p v-if="!config.revision">{{ t('config.oldNode') }}</p>
          <p v-if="config.isSelf">{{ t('config.self') }}</p>
          <p v-if="config.autoRemove">{{ t('config.auto') }}</p>
          <p v-if="config.labels?.['com.docker.compose.project']">{{ t('config.compose') }}</p>
        </div>
        <Tabs v-model="activeTab" class="min-h-0 flex-1 gap-0">
          <div class="mx-5 overflow-x-auto">
            <TabsList class="min-w-full">
              <TabsTrigger v-for="tab in tabs" :key="tab" :value="tab">{{ t(tab) }}</TabsTrigger>
            </TabsList>
          </div>
          <fieldset :disabled="saving" class="min-h-0 min-w-0 flex-1 overflow-y-auto px-5 py-5 text-sm">
            <TabsContent value="config.basicInfo">
              <div class="grid gap-4 sm:grid-cols-2">
                <label>{{ t('container.containerName') }}<Input v-model="draft.name" /></label>
                <label>{{ t('config.hostname') }}<Input v-model="draft.hostname" /></label>
                <label class="sm:col-span-2">{{ t('container.image') }}<Input v-model="draft.image" />
                  <span class="hint">{{ t('config.imageHint') }}</span>
                </label>
              </div>
              <dl>
                <div class="sm:col-span-2"><dt>{{ t('config.fullId') }}</dt><dd class="break-all font-mono">{{ config.fullId }}</dd></div>
                <div><dt>{{ t('config.created') }}</dt><dd>{{ config.created ? new Date(config.created).toLocaleString() : '—' }}</dd></div>
                <div><dt>{{ t('config.started') }}</dt><dd>{{ config.started && !config.started.startsWith('0001') ? new Date(config.started).toLocaleString() : '—' }}</dd></div>
              </dl>
            </TabsContent>
            <TabsContent value="config.network">
              <div class="field">
                <label for="config-network">{{ t('config.networkMode') }}</label>
                <EditableSelect id="config-network" v-model="draft.network" :label="t('config.networkMode')"
                  :options="['bridge', 'host', 'none', 'default']" :disabled="saving" />
                <span class="hint">{{ t('config.networkHint') }}</span>
              </div>
              <div class="flex items-center justify-between">
                <strong>{{ t('container.ports') }}</strong>
                <Button size="sm" variant="outline" @click="draft.ports.push({ hostIP: '', host: '', container: '', protocol: 'tcp' })">
                  <Plus />{{ t('container.addPort') }}
                </Button>
              </div>
              <div v-for="(p, i) in draft.ports" :key="i" class="grid grid-cols-2 items-end gap-2 sm:grid-cols-[1.5fr_1fr_1fr_1fr_auto]">
                <label>{{ t('config.hostIP') }}<Input v-model="p.hostIP" placeholder="0.0.0.0" /></label>
                <label>{{ t('container.hostPort') }}<Input v-model="p.host" inputmode="numeric" placeholder="8080" /></label>
                <label>{{ t('container.containerPort') }}<Input v-model="p.container" inputmode="numeric" placeholder="80" /></label>
                <div class="col-span-1 flex items-end gap-1 sm:contents">
                  <div class="field grow">
                    <label :for="'config-protocol-' + i">{{ t('config.protocol') }}</label>
                    <Select v-model="p.protocol" :disabled="saving">
                      <SelectTrigger :id="'config-protocol-' + i" class="w-full bg-background"><SelectValue /></SelectTrigger>
                      <SelectContent>
                        <SelectItem v-for="proto in ['tcp', 'udp', 'sctp']" :key="proto" :value="proto">
                          {{ proto.toUpperCase() }}
                        </SelectItem>
                      </SelectContent>
                    </Select>
                  </div>
                  <Button variant="ghost" size="icon" :aria-label="t('common.delete')" @click="draft.ports.splice(i, 1)"><Trash2 /></Button>
                </div>
              </div>
              <dl class="sm:grid-cols-3">
                <div><dt>{{ t('config.ipAddress') }}</dt><dd>{{ config.ipAddress || '—' }}</dd></div>
                <div><dt>{{ t('config.gateway') }}</dt><dd>{{ config.gateway || '—' }}</dd></div>
                <div><dt>{{ t('config.macAddress') }}</dt><dd>{{ config.macAddress || '—' }}</dd></div>
              </dl>
            </TabsContent>
            <TabsContent value="config.storage">
              <div class="flex justify-between items-center">
                <strong>{{ t('container.volumes') }}</strong>
                <Button size="sm" variant="outline" @click="draft.volumes.push({ host: '', container: '', mode: 'rw' })"><Plus />{{ t('container.addVolume') }}</Button>
              </div>
              <div v-for="(v, i) in draft.volumes" :key="i" class="grid grid-cols-2 items-end gap-2 sm:grid-cols-[1fr_1fr_auto_auto]">
                <label>{{ t('config.volumeSource') }}<Input v-model="v.host" placeholder="/srv/data" /></label>
                <label>{{ t('container.containerPath') }}<Input v-model="v.container" placeholder="/data" /></label>
                <label class="read-only">
                  <Checkbox :model-value="v.mode === 'ro'" :disabled="saving"
                    @update:model-value="checked => v.mode = checked === true ? 'ro' : 'rw'" />
                  {{ t('config.readOnly') }}
                </label>
                <Button class="justify-self-end" variant="ghost" size="icon" :aria-label="t('common.delete')" @click="draft.volumes.splice(i, 1)"><Trash2 /></Button>
              </div>
              <dl><div><dt>{{ t('config.workingDir') }}</dt><dd>{{ draft.workingDir || '/' }}</dd></div>
                <div><dt>Root FS</dt><dd>{{ config.readOnly ? 'ro' : 'rw' }}</dd></div>
              </dl>
            </TabsContent>
            <TabsContent value="container.envVars">
              <div class="flex flex-wrap items-center gap-2">
                <Button size="sm" variant="ghost" @click="reveal = !reveal">
                  <EyeOff v-if="reveal" /><Eye v-else />{{ t(reveal ? 'config.hide' : 'config.show') }}
                </Button>
                <Button size="sm" variant="outline" class="ml-auto" @click="importing = !importing">{{ t('config.envImport') }}</Button>
                <Button size="sm" variant="outline" @click="draft.env.unshift({ key: '', value: '' })"><Plus />{{ t('container.addEnv') }}</Button>
              </div>
              <div v-if="importing" class="space-y-2">
                <label>{{ t('config.envHint') }}<Textarea v-model="bulk" class="font-mono" placeholder="TZ=Asia/Shanghai" /></label>
                <Button size="sm" :disabled="!bulk.trim()" @click="importEnv">{{ t('config.importApply') }}</Button>
              </div>
              <div class="space-y-2">
                <div v-for="(e, i) in draft.env" :key="i" class="grid grid-cols-[minmax(0,2fr)_minmax(0,3fr)_auto] gap-2">
                  <Input v-model="e.key" :placeholder="t('container.key')" :aria-label="t('container.key')" autocomplete="off" />
                  <Textarea v-if="reveal" v-model="e.value" class="min-h-9 py-1.5 font-mono" :aria-label="t('container.value')" />
                  <Input v-else v-model="e.value" type="password" autocomplete="new-password" :aria-label="t('container.value')" />
                  <Button variant="ghost" size="icon" :aria-label="t('common.delete')" @click="draft.env.splice(i, 1)"><Trash2 /></Button>
                </div>
              </div>
            </TabsContent>
            <TabsContent value="config.resources">
              <div class="grid gap-4 sm:grid-cols-2">
                <label>{{ t('config.memory') }} (MiB)<Input type="number" v-model="draft.memory" min="0" /></label>
                <label>{{ t('config.cpus') }} ({{ t('config.cores') }})<Input type="number" v-model="draft.cpus" min="0" step="0.01" /></label>
              </div>
              <p class="hint">{{ t('config.zero') }}</p>
              <div class="field">
                <label for="config-restart">{{ t('container.restartPolicy') }}</label>
                <Select v-model="draft.restart" :disabled="saving">
                  <SelectTrigger id="config-restart" class="w-full bg-background"><SelectValue /></SelectTrigger>
                  <SelectContent>
                    <SelectItem v-for="(key, value) in restartPolicies" :key="value" :value="value">
                      {{ t('container.restartPolicies.' + key) }} ({{ value }})
                    </SelectItem>
                  </SelectContent>
                </Select>
              </div>
              <dl class="sm:grid-cols-3">
                <div><dt>{{ t('config.cpuShares') }}</dt><dd>{{ config.cpuShares || '—' }}</dd></div>
                <div><dt>{{ t('config.pidsLimit') }}</dt><dd>{{ (config.pidsLimit ?? 0) > 0 ? config.pidsLimit : t('config.unlimited') }}</dd></div>
                <div><dt>{{ t('config.oomKillDisable') }}</dt><dd>{{ t(config.oomKillDisable ? 'common.yes' : 'common.no') }}</dd></div>
              </dl>
            </TabsContent>
            <TabsContent value="config.security">
              <div class="flex items-center justify-between"><strong>{{ t('config.privileged') }}</strong><Switch v-model="draft.privileged" :aria-label="t('config.privileged')" /></div>
              <label>{{ t('config.user') }}<Input v-model="draft.user" placeholder="1000:1000" /></label>
              <label v-for="key in (['capAdd', 'capDrop'] as const)" :key="key">{{ t('config.' + key) }}<Input v-model="draft[key]" :placeholder="t('config.capHint')" /></label>
            </TabsContent>
            <TabsContent value="config.command">
              <p class="hint">{{ t('config.argsHint') }}</p>
              <label v-for="key in (['entrypoint', 'cmd'] as const)" :key="key">
                {{ t('config.' + key) }} ({{ key }})<Textarea v-model="draft[key]" class="font-mono" spellcheck="false" />
              </label>
              <label>{{ t('config.workingDir') }}<Input v-model="draft.workingDir" placeholder="/app" /></label>
            </TabsContent>
            <TabsContent value="config.processes">
              <div class="flex flex-wrap items-center gap-2">
                <Badge variant="secondary" class="tabular-nums">
                  {{ t('config.processesCount', { count: filteredProcesses.length }) }}
                </Badge>
                <div class="relative min-w-[180px] flex-1">
                  <Search class="pointer-events-none absolute left-3 top-1/2 size-4 -translate-y-1/2 text-muted-foreground" />
                  <Input
                    v-model="processesFilter"
                    class="bg-background pl-9"
                    :placeholder="t('config.processesFilter')"
                    :aria-label="t('config.processesFilter')"
                  />
                </div>
                <Button variant="outline" size="sm" :disabled="processesLoading" @click="loadProcesses">
                  <RefreshCw :class="{ 'animate-spin': processesLoading }" />
                  {{ t('common.refresh') }}
                </Button>
              </div>
              <div v-if="processesLoading && !processes" class="flex items-center justify-center py-10 text-muted-foreground">
                <Loader2 class="size-5 animate-spin" />
              </div>
              <div v-else-if="processesError" class="rounded-md border px-3 py-4 text-center text-sm text-muted-foreground">
                {{ processesError === 'notRunning' ? t('config.processesNotRunning') : t('config.processesLoadFailed') }}
              </div>
              <div v-else-if="!processes || processes.processes.length === 0" class="rounded-md border px-3 py-4 text-center text-sm text-muted-foreground">
                {{ t('config.processesEmpty') }}
              </div>
              <div v-else class="max-h-[420px] overflow-auto rounded-md border">
                <Table>
                  <TableHeader>
                    <TableRow>
                      <TableHead v-for="(title, index) in processes.titles" :key="index">{{ title }}</TableHead>
                    </TableRow>
                  </TableHeader>
                  <TableBody>
                    <TableRow v-for="(row, rowIndex) in filteredProcesses" :key="rowIndex">
                      <TableCell v-for="(cell, cellIndex) in row" :key="cellIndex" class="font-mono text-xs">
                        {{ cell }}
                      </TableCell>
                    </TableRow>
                  </TableBody>
                </Table>
                <div v-if="filteredProcesses.length === 0" class="px-3 py-4 text-center text-sm text-muted-foreground">
                  {{ t('common.none') }}
                </div>
              </div>
            </TabsContent>
          </fieldset>
        </Tabs>
        <div class="flex flex-wrap items-center justify-end gap-2 border-t px-5 py-4">
          <p aria-live="polite" class="mr-auto w-full text-xs sm:w-auto sm:flex-1"
            :class="error ? 'text-destructive' : changed && plan.recreate ? 'text-amber-700 dark:text-amber-400' : 'text-muted-foreground'">
            <template v-if="error">{{ t('config.' + error) }}</template>
            <template v-else-if="changed">{{ t('config.count', { count: plan.rows.length }) }} · {{ t(plan.recreate ? 'config.rebuild' : 'config.live') }}</template>
            <template v-else>{{ t('config.noChanges') }}</template>
          </p>
          <Button size="sm" variant="ghost" :disabled="saving" @click="close">{{ t('common.cancel') }}</Button>
          <Button size="sm" variant="outline" :disabled="!changed || !!error || saving" @click="reviewingChanges = true">{{ t('config.review') }}</Button>
          <Button size="sm" :disabled="!canSave" @click="requestSave"><Loader2 v-if="saving" class="animate-spin" />{{ t(saving ? 'config.saving' : 'common.save') }}</Button>
        </div>
        <RecreateContainerDialog v-model:visible="reviewingChanges" :plan="plan" :running="config.running"
          :has-healthcheck="config.has_healthcheck ?? null" :saving="saving" @confirm="submitChanges" />
      </template>
      <Loader2 v-else class="m-auto animate-spin" />
    </DialogContent>
  </Dialog>
</template>

<style scoped>
@reference "../../../styles/index.css";
[data-slot="tabs-content"] { @apply space-y-4; }
label, .field { @apply flex min-w-0 flex-col gap-1.5 text-sm font-medium; }
label.read-only { @apply h-9 flex-row items-center; }
dl { @apply grid gap-3 border-t pt-4 text-sm sm:grid-cols-2; }
dt, .hint { @apply text-xs font-normal leading-relaxed text-muted-foreground; }
dd { @apply mt-1 break-all; }
</style>
