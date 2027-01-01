<script setup lang="ts">
import { computed, onMounted, ref } from 'vue'
import { onBeforeRouteLeave } from 'vue-router'
import {
  Bell,
  BookOpen,
  CheckCircle2,
  Clock,
  Crosshair,
  Eye,
  EyeOff,
  Filter,
  KeyRound,
  Loader2,
  Lock,
  Plus,
  RefreshCw,
  Send,
  Server,
  X,
} from 'lucide-vue-next'
import { isAxiosError } from 'axios'
import { useI18n } from '@/composables/useI18n'
import { useToast } from '@/composables/useToast'
import { useConfirm } from '@/composables/useConfirm'
import { getErrorMessage } from '@/utils/request'
import { containerApi } from '@/features/container/api'
import {
  errorText,
  getNotifySettings,
  saveNotifySettings,
  testNotify,
  testWebhook,
  type HostAlertRules,
  type WebhookConfig,
  type NotifySettings,
} from './api'
import { Dialog, DialogContent, DialogDescription, DialogHeader, DialogTitle } from '@/components/ui/dialog'
import { Tabs, TabsContent, TabsList, TabsTrigger } from '@/components/ui/tabs'
import AlertHistory from './components/AlertHistory.vue'
import WebhookSettings from './components/WebhookSettings.vue'
import { emptyWebhook, validateWebhook } from './webhook'
import ShowdocGuideDialog from './components/ShowdocGuideDialog.vue'
import LoadingOverlay from '@/components/common/LoadingOverlay.vue'
import { Badge } from '@/components/ui/badge'
import { Button } from '@/components/ui/button'
import { Card, CardContent, CardDescription, CardHeader, CardTitle } from '@/components/ui/card'
import { Checkbox } from '@/components/ui/checkbox'
import { Input } from '@/components/ui/input'
import { Label } from '@/components/ui/label'
import { Switch } from '@/components/ui/switch'

const { t } = useI18n()
const toast = useToast()
const { confirm } = useConfirm()

const loading = ref(false)
const saving = ref(false)
const testing = ref(false)
const loadFailed = ref(false)
const showGuide = ref(false)
const showToken = ref(false)
const customContainerInput = ref('')
const containerNames = ref<string[]>([])

const hostMetrics = [
  { enabled: 'cpu_enabled', threshold: 'cpu_threshold', label: 'notify.hostCpu' },
  { enabled: 'memory_enabled', threshold: 'memory_threshold', label: 'notify.hostMemory' },
  { enabled: 'disk_enabled', threshold: 'disk_threshold', label: 'notify.hostDisk' },
] as const

type NotifyForm = NotifySettings & { webhook: WebhookConfig; host_rules: HostAlertRules }
const saved = ref<NotifyForm>(emptySettings())
const form = ref<NotifyForm>(emptySettings())

const tokenPlaceholder = computed(() =>
  saved.value.has_token ? t('notify.tokenKeep') : t('notify.tokenPlaceholder')
)

const containerOptions = computed(() => {
  const names = [...containerNames.value]
  for (const name of form.value.containers) {
    if (name && !names.includes(name)) names.push(name)
  }
  return names
})

function defaultHostRules(): HostAlertRules {
  return {
    cpu_enabled: false,
    cpu_threshold: 90,
    memory_enabled: false,
    memory_threshold: 90,
    disk_enabled: false,
    disk_threshold: 85,
    sustain_minutes: 2,
    node_offline: false,
  }
}

function emptySettings(): NotifyForm {
  return {
    webhook: emptyWebhook(),
    host_rules: defaultHostRules(),
    enabled: false,
    token: '',
    token_mask: '',
    has_token: false,
    all_containers: true,
    containers: [],
    exit_nonzero: true,
    unhealthy: true,
    restart_storm: true,
    recovery: true,
    cooldown_minutes: 10,
  }
}

function toggleContainer(name: string) {
  const idx = form.value.containers.indexOf(name)
  if (idx >= 0) {
    form.value.containers.splice(idx, 1)
  } else {
    form.value.containers.push(name)
  }
}

function addCustomContainer() {
  const name = customContainerInput.value.trim()
  if (!name) return
  if (!form.value.containers.includes(name)) {
    form.value.containers.push(name)
  }
  customContainerInput.value = ''
}

async function loadContainers() {
  try {
    const list = await containerApi.list()
    containerNames.value = list.map((item) => item.name).filter(Boolean)
  } catch {
    containerNames.value = []
  }
}

function applySettings(data: NotifySettings) {
  const defaults = emptySettings()
  saved.value = {
    ...defaults,
    ...data,
    webhook: { ...defaults.webhook, ...data.webhook },
    host_rules: { ...defaults.host_rules, ...data.host_rules },
    token: '',
    containers: data.containers ?? [],
  }
  form.value = {
    ...saved.value,
    webhook: { ...saved.value.webhook },
    host_rules: { ...saved.value.host_rules },
    containers: [...saved.value.containers],
  }
}

async function loadSettings() {
  loading.value = true
  loadFailed.value = false
  try {
    const { data } = await getNotifySettings()
    applySettings(data)
  } catch (error) {
    loadFailed.value = true
    toast.error(errorText(error, t('notify.loadFailed')))
  } finally {
    loading.value = false
  }
}

function notifyFallbackError(error: unknown, fallback: string) {
  if (isAxiosError(error)) {
    const status = error.response?.status ?? 0
    if (status === 401 || status === 403 || status >= 500 || getErrorMessage(error.response?.data)) {
      return
    }
    if (!error.response && error.message) return
  }
  toast.error(errorText(error, fallback))
}

function validateHostRules(rules: HostAlertRules) {
  for (const metric of hostMetrics) {
    const threshold = rules[metric.threshold]
    if (!Number.isFinite(threshold) || threshold < 1 || threshold > 100) {
      return t('notify.invalidHostThreshold', { metric: t(metric.label) })
    }
  }
  const minutes = rules.sustain_minutes
  if (!Number.isInteger(minutes) || minutes < 1 || minutes > 60) {
    return t('notify.invalidHostSustain')
  }
}

async function handleSave() {
  if (loading.value || loadFailed.value || saving.value) return
  const invalid = validateWebhook(form.value.webhook)
  if (invalid) return toast.error(t(invalid))
  const hostError = validateHostRules(form.value.host_rules)
  if (hostError) return toast.error(hostError)
  saving.value = true
  try {
    const { data } = await saveNotifySettings({ ...form.value, containers: form.value.containers || [] })
    applySettings(data)
    toast.success(t('notify.saved'))
  } catch (error) {
    notifyFallbackError(error, t('notify.saveFailed'))
  } finally {
    saving.value = false
  }
}

async function handleTest(channel: 'showdoc' | 'webhook') {
  if (channel === 'webhook') {
    const invalid = validateWebhook(form.value.webhook, true)
    if (invalid) return toast.error(t(invalid))
  }
  testing.value = true
  try {
    if (channel === 'webhook') await testWebhook(form.value.webhook)
    else await testNotify(form.value.token || '')
    toast.success(t('notify.testSent'))
  } catch (error) {
    notifyFallbackError(error, t('notify.testFailed'))
  } finally {
    testing.value = false
  }
}

const tab = ref('alerts')
const emit = defineEmits<{ close: [] }>()
const dirty = computed(() => JSON.stringify(form.value) !== JSON.stringify(saved.value) || !!customContainerInput.value.trim())

async function close() {
  if (saving.value || testing.value) return
  if (dirty.value && !await confirm({ description: t('notify.discard'), destructive: true })) return
  emit('close')
}

// Navigating away unmounts the host route and would silently drop unsaved edits.
onBeforeRouteLeave(async () => {
  if (!dirty.value) return true
  return await confirm({ description: t('notify.discard'), destructive: true })
})

onMounted(() => {
  loadSettings()
  loadContainers()
})
</script>

<template>
  <Dialog open @update:open="open => !open && close()">
    <DialogContent class="flex h-[min(760px,90dvh)] min-w-0 flex-col gap-0 overflow-hidden p-0 sm:max-w-3xl"
      :show-close-button="!saving && !testing">
      <DialogHeader class="px-5 pt-5 pb-4 text-left">
        <DialogTitle class="flex items-center gap-2 pr-8"><Bell class="size-5" />{{ t('notify.title') }}</DialogTitle>
        <DialogDescription>{{ t('notify.intro') }}</DialogDescription>
      </DialogHeader>
      <!-- Restoring focus after a nested dialog closes must not change the active tab. -->
      <Tabs v-model="tab" activation-mode="manual" class="min-h-0 flex-1 gap-0">
        <TabsList class="mx-5 mb-3 grid w-auto grid-cols-3">
          <TabsTrigger class="max-sm:px-1 max-sm:text-xs" value="alerts">{{ t('notify.alerts') }}</TabsTrigger>
          <TabsTrigger class="max-sm:px-1 max-sm:text-xs" value="checks">{{ t('notify.checks') }}</TabsTrigger>
          <TabsTrigger class="max-sm:px-1 max-sm:text-xs" value="history">{{ t('notify.history') }}</TabsTrigger>
        </TabsList>
        <TabsContent value="alerts" class="flex min-h-0 flex-col overflow-hidden">
          <div v-if="loadFailed" role="alert" class="m-auto space-y-3 text-center text-sm">
            <p>{{ t('notify.loadFailed') }}</p>
            <Button variant="outline" @click="loadSettings"><RefreshCw />{{ t('common.refresh') }}</Button>
          </div>
          <template v-else>
            <div class="relative min-h-0 flex-1 space-y-3 overflow-y-auto px-5 pb-4" :inert="loading || saving">
              <LoadingOverlay :loading="loading" />
              <div class="flex flex-wrap items-center justify-between gap-2">
                <div class="flex items-center gap-2.5">
                  <Switch id="notify-enabled" v-model="form.enabled" />
                  <Label for="notify-enabled">{{ t('notify.enabled') }}</Label>
                </div>
                <Button variant="outline" size="sm" @click="showGuide = true">
                  <BookOpen />{{ t('notify.openGuide') }}
                </Button>
              </div>
              <p class="text-xs text-muted-foreground">{{ t('notify.pageIntro') }}</p>
              <!-- Token -->
              <Card class="gap-3 py-4 shadow-none">
                <CardHeader>
                  <div class="flex items-start gap-3">
                    <div class="size-8 rounded-lg bg-muted flex items-center justify-center shrink-0 mt-0.5">
                      <KeyRound class="size-4 text-muted-foreground" />
                    </div>
                    <div>
                      <CardTitle class="text-sm">{{ t('notify.token') }}</CardTitle>
                      <CardDescription class="mt-1">{{ t('notify.tokenTip') }}</CardDescription>
                    </div>
                  </div>
                </CardHeader>
                <CardContent class="space-y-3">
                  <div class="relative w-full">
                    <Lock class="absolute left-3 top-1/2 -translate-y-1/2 size-4 text-muted-foreground pointer-events-none" />
                    <Input
                      v-model="form.token"
                      :type="showToken ? 'text' : 'password'"
                      :placeholder="tokenPlaceholder"
                      class="pl-9 pr-9 font-mono" :aria-label="t('notify.token')"
                    />
                    <Button variant="plain"
                      type="button"
                      class="absolute right-2.5 top-1/2 -translate-y-1/2 text-muted-foreground hover:text-foreground"
                      :aria-label="t(showToken ? 'config.hide' : 'config.show')"
                      @click="showToken = !showToken"
                    >
                      <EyeOff v-if="showToken" class="size-4" />
                      <Eye v-else class="size-4" />
                    </Button>
                  </div>

                  <div v-if="saved.has_token" class="inline-flex items-center gap-2 rounded-md border bg-muted/40 px-3 py-1.5 text-xs">
                    <CheckCircle2 class="size-3.5 text-emerald-600 dark:text-emerald-400" />
                    <span class="text-muted-foreground">{{ t('notify.tokenCurrent') }}</span>
                    <code class="font-mono font-semibold">{{ saved.token_mask }}</code>
                  </div>
                </CardContent>
              </Card>

              <WebhookSettings v-model="form.webhook" :busy="loading || testing || saving" @test="handleTest('webhook')" />

              <!-- Scope -->
              <Card class="gap-3 py-4 shadow-none">
                <CardHeader>
                  <div class="flex items-start gap-3">
                    <div class="size-8 rounded-lg bg-muted flex items-center justify-center shrink-0 mt-0.5">
                      <Crosshair class="size-4 text-muted-foreground" />
                    </div>
                    <div>
                      <CardTitle class="text-sm">{{ t('notify.scope') }}</CardTitle>
                      <CardDescription class="mt-1">{{ t('notify.containersTip') }}</CardDescription>
                    </div>
                  </div>
                </CardHeader>
                <CardContent class="space-y-4">
                  <div class="grid grid-cols-1 sm:grid-cols-2 gap-3">
                    <Button variant="plain"
                      type="button"
                      class="flex items-center gap-2.5 rounded-lg border px-4 py-3 text-left text-sm font-medium transition-colors cursor-pointer"
                      :class="form.all_containers
                        ? 'border-primary bg-primary/5 text-foreground'
                        : 'hover:bg-muted/50 text-muted-foreground'"
                      @click="form.all_containers = true"
                    >
                      <span
                        class="size-4 rounded-full border flex items-center justify-center shrink-0"
                        :class="form.all_containers ? 'border-primary' : 'border-muted-foreground/40'"
                      >
                        <span v-if="form.all_containers" class="size-2 rounded-full bg-primary" />
                      </span>
                      <span>{{ t('notify.allContainers') }}</span>
                    </Button>

                    <Button variant="plain"
                      type="button"
                      class="flex items-center gap-2.5 rounded-lg border px-4 py-3 text-left text-sm font-medium transition-colors cursor-pointer"
                      :class="!form.all_containers
                        ? 'border-primary bg-primary/5 text-foreground'
                        : 'hover:bg-muted/50 text-muted-foreground'"
                      @click="form.all_containers = false"
                    >
                      <span
                        class="size-4 rounded-full border flex items-center justify-center shrink-0"
                        :class="!form.all_containers ? 'border-primary' : 'border-muted-foreground/40'"
                      >
                        <span v-if="!form.all_containers" class="size-2 rounded-full bg-primary" />
                      </span>
                      <span>{{ t('notify.selectedContainers') }}</span>
                    </Button>
                  </div>

                  <div v-if="!form.all_containers" class="space-y-3 rounded-lg border bg-muted/20 p-3.5">
                    <div v-if="form.containers.length > 0" class="flex flex-wrap gap-1.5">
                      <Badge
                        v-for="name in form.containers"
                        :key="name"
                        variant="secondary"
                        class="max-w-full gap-1 font-mono break-all whitespace-normal"
                      >
                        {{ name }}
                        <Button variant="plain" type="button" class="hover:text-destructive" @click="toggleContainer(name)">
                          <X class="size-3" />
                        </Button>
                      </Badge>
                    </div>

                    <div class="flex gap-2">
                      <Input
                        v-model="customContainerInput"
                        :placeholder="t('notify.containersPlaceholder')"
                        class="h-8 text-xs font-mono bg-background"
                        @keyup.enter.prevent="addCustomContainer"
                      />
                      <Button type="button" variant="outline" size="sm" @click="addCustomContainer">
                        <Plus />
                        {{ t('common.create') }}
                      </Button>
                    </div>

                    <div v-if="containerOptions.length > 0" class="flex flex-wrap gap-2 pt-1">
                      <Button variant="plain"
                        v-for="name in containerOptions"
                        :key="name"
                        type="button"
                        class="inline-flex max-w-full break-all items-center gap-1.5 rounded-md border px-2.5 py-1 text-xs font-mono transition-colors cursor-pointer"
                        :class="form.containers.includes(name)
                          ? 'bg-primary text-primary-foreground border-primary'
                          : 'bg-background hover:bg-muted'"
                        @click="toggleContainer(name)"
                      >
                        {{ name }}
                      </Button>
                    </div>
                  </div>
                </CardContent>
              </Card>

              <!-- Rules -->
              <Card class="gap-3 py-4 shadow-none">
                <CardHeader>
                  <div class="flex items-start gap-3">
                    <div class="size-8 rounded-lg bg-muted flex items-center justify-center shrink-0 mt-0.5">
                      <Filter class="size-4 text-muted-foreground" />
                    </div>
                    <div>
                      <CardTitle class="text-sm">{{ t('notify.rules') }}</CardTitle>
                      <CardDescription class="mt-1">{{ t('notify.rulesTip') }}</CardDescription>
                    </div>
                  </div>
                </CardHeader>
                <CardContent>
                  <div class="grid grid-cols-1 sm:grid-cols-2 gap-3">
                    <label class="flex items-center gap-2.5 rounded-lg border p-3 cursor-pointer hover:bg-muted/40 transition-colors">
                      <Checkbox v-model="form.exit_nonzero" />
                      <span class="text-sm">{{ t('notify.ruleExit') }}</span>
                    </label>
                    <label class="flex items-center gap-2.5 rounded-lg border p-3 cursor-pointer hover:bg-muted/40 transition-colors">
                      <Checkbox v-model="form.unhealthy" />
                      <span class="text-sm">{{ t('notify.ruleUnhealthy') }}</span>
                    </label>
                    <label class="flex items-center gap-2.5 rounded-lg border p-3 cursor-pointer hover:bg-muted/40 transition-colors">
                      <Checkbox v-model="form.restart_storm" />
                      <span class="text-sm">{{ t('notify.ruleRestart') }}</span>
                    </label>
                    <label class="flex items-center gap-2.5 rounded-lg border p-3 cursor-pointer hover:bg-muted/40 transition-colors">
                      <Checkbox v-model="form.recovery" />
                      <span class="text-sm">{{ t('notify.ruleRecovery') }}</span>
                    </label>
                  </div>
                </CardContent>
              </Card>

              <Card class="gap-3 py-4 shadow-none">
                <CardHeader>
                  <div class="flex items-center gap-3">
                    <div class="flex size-8 shrink-0 items-center justify-center rounded-lg bg-muted">
                      <Server class="size-4 text-muted-foreground" />
                    </div>
                    <CardTitle class="text-sm">{{ t('notify.hostAlerts') }}</CardTitle>
                  </div>
                </CardHeader>
                <CardContent class="space-y-4">
                  <div class="grid gap-2 sm:grid-cols-3">
                    <div v-for="metric in hostMetrics" :key="metric.enabled"
                      class="flex flex-wrap items-center justify-between gap-2 rounded-lg border p-3 sm:flex-col sm:items-start">
                      <div class="flex items-center gap-2">
                        <Switch :id="metric.enabled" v-model="form.host_rules[metric.enabled]" />
                        <Label :for="metric.enabled">{{ t(metric.label) }}</Label>
                      </div>
                      <div class="flex items-center gap-2 text-sm text-muted-foreground">
                        <Input :id="metric.threshold" v-model.number="form.host_rules[metric.threshold]"
                          type="number" min="1" max="100" step="any" :disabled="!form.host_rules[metric.enabled]"
                          :aria-label="t('notify.hostThreshold', { metric: t(metric.label) })"
                          class="h-8 w-24 text-foreground tabular-nums" />
                        %
                      </div>
                    </div>
                  </div>
                  <div class="flex flex-wrap items-center justify-between gap-2">
                    <div class="min-w-0 space-y-1 sm:flex-1">
                      <Label for="sustain_minutes">{{ t('notify.hostSustain') }}</Label>
                      <p class="text-xs text-muted-foreground">{{ t('notify.hostSustainTip') }}</p>
                    </div>
                    <div class="flex items-center gap-2">
                      <Input id="sustain_minutes" v-model.number="form.host_rules.sustain_minutes"
                        type="number" min="1" max="60" step="1" class="h-8 w-20 tabular-nums" />
                      <span class="text-xs text-muted-foreground">{{ t('notify.hostSustainRange') }}</span>
                    </div>
                  </div>
                  <div class="flex items-center justify-between gap-3 border-t pt-3">
                    <div class="space-y-1">
                      <Label for="node_offline">{{ t('notify.workerOffline') }}</Label>
                      <p class="text-xs text-muted-foreground">{{ t('notify.workerOfflineTip') }}</p>
                    </div>
                    <Switch id="node_offline" v-model="form.host_rules.node_offline" />
                  </div>
                </CardContent>
              </Card>

              <!-- Cooldown -->
              <Card class="gap-3 py-4 shadow-none">
                <CardHeader>
                  <div class="flex items-start gap-3">
                    <div class="size-8 rounded-lg bg-muted flex items-center justify-center shrink-0 mt-0.5">
                      <Clock class="size-4 text-muted-foreground" />
                    </div>
                    <div>
                      <CardTitle class="text-sm">{{ t('notify.cooldown') }}</CardTitle>
                      <CardDescription class="mt-1">{{ t('notify.cooldownTip') }}</CardDescription>
                    </div>
                  </div>
                </CardHeader>
                <CardContent>
                  <div class="flex items-center gap-2.5">
                    <Input
                      type="number"
                      min="1"
                      max="1440"
                      :model-value="form.cooldown_minutes"
                      class="w-32 font-mono tabular-nums"
                      @update:model-value="(v) => form.cooldown_minutes = Math.min(1440, Math.max(1, Number(v) || 1))"
                    />
                    <span class="text-xs text-muted-foreground">min (1 - 1440)</span>
                  </div>
                </CardContent>
              </Card>
            </div>
            <div class="flex shrink-0 flex-wrap justify-end gap-2 border-t px-5 py-3">
              <Button variant="outline" :disabled="loading || testing || saving" @click="handleTest('showdoc')">
                <Loader2 v-if="testing" class="animate-spin" /><Send v-else />{{ t('notify.showdocTest') }}
              </Button>
              <Button data-testid="save-alerts" :disabled="loading || testing || saving" @click="handleSave">
                <Loader2 v-if="saving" class="animate-spin" />{{ t('common.save') }}
              </Button>
            </div>
          </template>
        </TabsContent>
        <TabsContent value="checks" class="min-h-0 overflow-y-auto px-5 pb-5">
          <slot name="checks" />
        </TabsContent>
        <TabsContent value="history" class="min-h-0 overflow-y-auto px-5 pb-5">
          <AlertHistory />
        </TabsContent>
      </Tabs>
      <ShowdocGuideDialog v-model="showGuide" />
    </DialogContent>
  </Dialog>
</template>
