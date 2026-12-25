<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { isAxiosError } from 'axios'
import { Copy, Download, Loader2, Save } from 'lucide-vue-next'
import { useI18n } from '@/composables/useI18n'
import { useToast } from '@/composables/useToast'
import { useConfirm } from '@/composables/useConfirm'
import { copyText } from '@/utils/clipboard'
import { handleUnauthorized } from '@/utils/request'
import { containerApi } from '../api'
import {
  generateComposeYaml,
  generateDockerRunCommand,
  sanitizeServiceName,
  type ContainerExportResult,
} from '../export'
import type { ContainerConfig } from '../types'
import { suggestComposeProjectName, validateComposeProjectName } from '@/features/compose/projectName'
import {
  composeApi,
  ComposeExclusiveUnsupported,
  ComposeProjectExists,
  ComposeSaveUnconfirmed,
  ComposeUnauthorized,
} from '@/features/compose/api'
import { Button } from '@/components/ui/button'
import { Badge } from '@/components/ui/badge'
import { Checkbox } from '@/components/ui/checkbox'
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from '@/components/ui/dialog'
import { Input } from '@/components/ui/input'
import { Label } from '@/components/ui/label'

const props = defineProps<{
  visible: boolean
  containerId: string
  containerName: string
  nodeId: string
  nodeName: string
}>()

const emit = defineEmits<{
  'update:visible': [value: boolean]
}>()

const { t } = useI18n()
const toast = useToast()
const { confirm } = useConfirm()

const activeTab = ref<'compose' | 'dockerRun'>('compose')
const maskSensitiveEnv = ref(true)
const config = ref<ContainerConfig | null>(null)
const loading = ref(false)
const loadError = ref('')
const savePanelOpen = ref(false)
const projectName = ref('')
const projectNameError = ref('')
const saving = ref(false)

const shortId = computed(() => props.containerId.slice(0, 12))
const targetNodeDisplay = computed(() => props.nodeName || t('node.master'))

const dialogVisible = computed({
  get: () => props.visible,
  set: (value: boolean) => {
    if (value) emit('update:visible', true)
    else closeDialog()
  },
})

interface SafeExportResult {
  result: ContainerExportResult
  error: string
}

function safeGenerate(generate: () => ContainerExportResult): SafeExportResult {
  try {
    return { result: generate(), error: '' }
  } catch {
    return {
      result: { text: '', maskedCount: 0, warnings: [] },
      error: t('container.exportConfig.generationFailed'),
    }
  }
}

const composeExport = computed<SafeExportResult>(() => {
  const current = config.value
  if (!current) return { result: { text: '', maskedCount: 0, warnings: [] }, error: '' }
  return safeGenerate(() => generateComposeYaml(current, { maskSensitiveEnv: maskSensitiveEnv.value }))
})

const dockerRunExport = computed<SafeExportResult>(() => {
  const current = config.value
  if (!current) return { result: { text: '', maskedCount: 0, warnings: [] }, error: '' }
  return safeGenerate(() => generateDockerRunCommand(current, { maskSensitiveEnv: maskSensitiveEnv.value }))
})

const composeResult = computed(() => composeExport.value.result)
const dockerRunResult = computed(() => dockerRunExport.value.result)
const currentResult = computed(() =>
  activeTab.value === 'compose' ? composeResult.value : dockerRunResult.value,
)
const generationError = computed(() =>
  activeTab.value === 'compose' ? composeExport.value.error : dockerRunExport.value.error,
)

const warningMessages = computed(() =>
  currentResult.value.warnings.map((code) => {
    const key = code === 'legacyLimited' ? 'legacy' : code
    return t(`container.exportConfig.${key}`)
  }),
)

const canExport = computed(
  () => !!config.value && !loading.value && !generationError.value && currentResult.value.text.length > 0,
)

const canSave = computed(
  () => activeTab.value === 'compose' && canExport.value &&
    composeResult.value.text.length > 0 && !generationError.value,
)

watch(projectName, () => {
  if (projectNameError.value) projectNameError.value = ''
})

let inspectController: AbortController | undefined
let loadSeq = 0

function resetState() {
  loadSeq++
  inspectController?.abort()
  inspectController = undefined
  config.value = null
  loading.value = false
  loadError.value = ''
  maskSensitiveEnv.value = true
  activeTab.value = 'compose'
  saving.value = false
  savePanelOpen.value = false
  projectName.value = ''
  projectNameError.value = ''
}

function closeDialog() {
  resetState()
  emit('update:visible', false)
}

async function loadConfig() {
  const seq = ++loadSeq
  inspectController?.abort()
  const controller = new AbortController()
  inspectController = controller
  config.value = null
  loadError.value = ''
  loading.value = true
  try {
    const result = await containerApi.inspect(props.containerId, props.nodeId, {
      signal: controller.signal,
      suppressErrorMessage: true,
    })
    if (seq !== loadSeq || controller.signal.aborted) return
    config.value = result
  } catch (error) {
    if (seq !== loadSeq || controller.signal.aborted) return
    if (isAxiosError(error) && error.response?.status === 401) {
      handleUnauthorized()
      closeDialog()
      return
    }
    loadError.value = t('container.exportConfig.inspectFailed')
  } finally {
    if (seq === loadSeq) loading.value = false
  }
}

watch(
  [() => props.visible, () => props.containerId, () => props.nodeId],
  ([visible]) => {
    resetState()
    if (visible && props.containerId) void loadConfig()
  },
  { immediate: true },
)

async function copyResult() {
  if (!canExport.value) return
  const text = currentResult.value.text
  const copied = await copyText(text)
  if (copied) toast.success(t('container.exportConfig.copied'))
  else toast.error(t('container.exportConfig.copyFailed'))
}

function downloadResult() {
  if (!canExport.value) return
  const result = currentResult.value
  let filename: string
  let content: string
  if (activeTab.value === 'compose') {
    filename = 'docker-compose.yml'
    content = result.text.replace(/\r\n?/g, '\n')
  } else {
    const safeName = sanitizeServiceName(props.containerName || props.containerId)
    filename = `${safeName}-run.sh`
    content = `#!/bin/sh\n${result.text.replace(/\r\n?/g, '\n')}\n`
  }
  const blob = new Blob([content], { type: 'text/plain;charset=utf-8' })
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

function toggleSavePanel() {
  if (!canSave.value) return
  savePanelOpen.value = !savePanelOpen.value
  projectName.value = savePanelOpen.value ? suggestComposeProjectName(props.containerName) : ''
  projectNameError.value = ''
}

function closeSavePanel() {
  savePanelOpen.value = false
  projectName.value = ''
  projectNameError.value = ''
}

async function saveProject() {
  if (saving.value || !canSave.value) return
  const validation = validateComposeProjectName(projectName.value)
  if (validation) {
    projectNameError.value = t(validation === 'required' ? 'compose.nameRequired' : 'compose.nameInvalid')
    return
  }
  projectNameError.value = ''

  const snapshot = Object.freeze({
    name: projectName.value.trim(),
    content: composeResult.value.text,
    nodeId: props.nodeId,
    nodeName: targetNodeDisplay.value,
    containerId: props.containerId,
    masked: maskSensitiveEnv.value,
    maskedCount: composeResult.value.maskedCount,
  })

  let confirmed = true
  if (snapshot.masked && snapshot.maskedCount > 0) {
    confirmed = await confirm({
      description: t('container.exportConfig.maskedSaveConfirm', { count: snapshot.maskedCount }),
      confirmText: t('common.confirm'),
      cancelText: t('common.cancel'),
    })
  } else if (!snapshot.masked) {
    confirmed = await confirm({
      destructive: true,
      description: t('container.exportConfig.rawSaveConfirm'),
      confirmText: t('common.confirm'),
      cancelText: t('common.cancel'),
    })
  }
  if (!confirmed) return
  if (
    !props.visible ||
    props.nodeId !== snapshot.nodeId ||
    props.containerId !== snapshot.containerId
  ) return

  saving.value = true
  try {
    await composeApi.createExclusive({
      name: snapshot.name,
      content: snapshot.content,
      nodeId: snapshot.nodeId,
    })
    toast.success(
      t('container.exportConfig.saved', { node: snapshot.nodeName, name: snapshot.name }),
    )
    closeSavePanel()
  } catch (error) {
    if (error instanceof ComposeProjectExists) {
      const message = t('container.exportConfig.exists')
      projectNameError.value = message
      toast.error(message)
    } else if (error instanceof ComposeExclusiveUnsupported) {
      toast.error(t('container.exportConfig.legacyExclusiveCreate'))
    } else if (error instanceof ComposeSaveUnconfirmed) {
      toast.warning(t('container.exportConfig.saveUnconfirmed'))
    } else if (error instanceof ComposeUnauthorized) {
      closeDialog()
    } else {
      toast.error(error instanceof Error ? error.message : String(error))
    }
  } finally {
    saving.value = false
  }
}
</script>

<template>
  <Dialog v-model:open="dialogVisible">
    <DialogContent
      :class="'sm:max-w-[900px] max-h-[85dvh] flex flex-col'"
      data-testid="export-dialog-content"
      @interact-outside.prevent
    >
      <DialogHeader class="pr-8">
        <DialogTitle>{{ t('container.exportConfig.title') }}</DialogTitle>
        <DialogDescription class="mt-1 font-mono text-xs">
          {{ containerName }} · {{ targetNodeDisplay }} · {{ shortId }}
        </DialogDescription>
      </DialogHeader>

      <div class="flex min-h-0 flex-1 flex-col gap-3">
        <div class="flex flex-wrap items-center gap-2" role="tablist">
          <Button
            type="button"
            role="tab"
            size="sm"
            data-testid="export-tab-compose"
            :aria-selected="activeTab === 'compose'"
            :variant="activeTab === 'compose' ? 'default' : 'outline'"
            @click="activeTab = 'compose'"
          >
            {{ t('container.exportConfig.composeTab') }}
          </Button>
          <Button
            type="button"
            role="tab"
            size="sm"
            data-testid="export-tab-dockerRun"
            :aria-selected="activeTab === 'dockerRun'"
            :variant="activeTab === 'dockerRun' ? 'default' : 'outline'"
            @click="activeTab = 'dockerRun'"
          >
            {{ t('container.exportConfig.dockerRunTab') }}
          </Button>
        </div>

        <div class="flex flex-wrap items-center gap-3">
          <div class="flex items-center gap-2">
            <Checkbox id="export-mask" v-model="maskSensitiveEnv" data-testid="export-mask" />
            <Label for="export-mask" class="text-xs font-normal cursor-pointer">
              {{ t('container.exportConfig.mask') }}
            </Label>
          </div>
          <Badge v-if="currentResult.maskedCount > 0" variant="warning" data-testid="export-masked-count">
            {{ t('container.exportConfig.masked', { count: currentResult.maskedCount }) }}
          </Badge>
        </div>

        <div v-if="loading" class="flex items-center gap-2 py-10 text-sm text-muted-foreground" data-testid="export-loading">
          <Loader2 class="size-4 animate-spin" />
          {{ t('common.loading') }}
        </div>
        <div v-else-if="loadError" class="rounded-lg border border-destructive/40 p-3 text-sm text-destructive" data-testid="export-load-error">
          {{ loadError }}
        </div>
        <template v-else-if="config">
          <div
            v-if="warningMessages.length"
            class="rounded-lg border border-amber-500/40 bg-amber-500/5 p-3 text-xs"
            data-testid="export-warnings"
          >
            <ul class="list-disc space-y-1 pl-4">
              <li v-for="(warning, index) in warningMessages" :key="index">{{ warning }}</li>
            </ul>
          </div>

          <div v-if="generationError" class="text-sm text-destructive" data-testid="export-generation-error">
            {{ generationError }}
          </div>

          <div class="flex min-h-0 flex-1 flex-col gap-2">
            <div class="flex items-center justify-between text-xs text-muted-foreground">
              <code v-if="activeTab === 'compose'">docker-compose.yml</code>
              <code v-else>{{ sanitizeServiceName(containerName || containerId) }}-run.sh</code>
            </div>
            <pre
              class="max-h-[45dvh] flex-1 overflow-auto rounded-lg border bg-zinc-950 p-3 font-mono text-xs leading-relaxed text-zinc-200"
              data-testid="export-preview"
            ><code>{{ currentResult.text }}</code></pre>
          </div>

          <div
            v-if="savePanelOpen && activeTab === 'compose'"
            class="flex flex-col gap-3 rounded-lg border p-3"
            data-testid="save-panel"
          >
            <div class="flex flex-col gap-1.5">
              <Label for="export-project-name">{{ t('compose.projectName') }}</Label>
              <Input
                id="export-project-name"
                v-model="projectName"
                :placeholder="t('compose.projectNamePlaceholder')"
                data-testid="project-name-input"
              />
              <p v-if="projectNameError" class="text-xs text-destructive" data-testid="project-name-error">
                {{ projectNameError }}
              </p>
            </div>
            <p class="text-xs text-muted-foreground">
              {{ t('container.exportConfig.target', { node: targetNodeDisplay }) }}
            </p>
            <div class="flex flex-wrap justify-end gap-2">
              <Button variant="outline" size="sm" :disabled="saving" @click="closeSavePanel">
                {{ t('common.cancel') }}
              </Button>
              <Button size="sm" data-testid="confirm-save" :disabled="saving" @click="saveProject">
                {{ saving ? t('container.exportConfig.saving') : t('container.exportConfig.confirmSave') }}
              </Button>
            </div>
          </div>
        </template>
      </div>

      <DialogFooter class="flex flex-wrap gap-2 sm:justify-between">
        <div class="flex flex-wrap items-center gap-2">
          <Button
            variant="outline"
            data-testid="export-copy"
            :disabled="!canExport"
            @click="copyResult"
          >
            <Copy />
            {{ t('container.exportConfig.copy') }}
          </Button>
          <Button
            variant="outline"
            data-testid="export-download"
            :disabled="!canExport"
            @click="downloadResult"
          >
            <Download />
            {{ t('container.exportConfig.download') }}
          </Button>
          <Button
            v-if="activeTab === 'compose'"
            variant="outline"
            data-testid="open-save-panel"
            :disabled="!canSave"
            @click="toggleSavePanel"
          >
            <Save />
            {{ t('container.exportConfig.save') }}
          </Button>
        </div>
        <Button variant="outline" data-testid="export-close" @click="closeDialog">
          {{ t('common.close') }}
        </Button>
      </DialogFooter>
    </DialogContent>
  </Dialog>
</template>
