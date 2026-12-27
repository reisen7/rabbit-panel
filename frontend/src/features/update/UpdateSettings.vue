<script setup lang="ts">
import { computed, onMounted } from 'vue'
import { ExternalLink, Loader2, RefreshCw } from 'lucide-vue-next'
import { useI18n } from '@/composables/useI18n'
import { useToast } from '@/composables/useToast'
import { useUpdateStore } from './store'
import { formatShortCommit } from './display'
import UpdateBanner from './components/UpdateBanner.vue'
import { Alert, AlertDescription } from '@/components/ui/alert'
import { Button } from '@/components/ui/button'
import { Card, CardContent, CardHeader, CardTitle } from '@/components/ui/card'

const { t } = useI18n()
const toast = useToast()
const updateStore = useUpdateStore()
const imageReference = computed(() => {
  const info = updateStore.info
  return info ? `${info.image}:${info.image_tag}` : ''
})

function formatTime(value?: string): string {
  if (!value) return '-'
  const date = new Date(value)
  return Number.isNaN(date.getTime()) ? value : date.toLocaleString()
}

async function handleRunUpdate() {
  updateStore.openDialog()
  try {
    const message = await updateStore.runUpdate()
    toast.success(message)
  } catch {
    // handled by interceptor
  }
}

async function handleIgnore() {
  if (await updateStore.ignoreVersion()) toast.success(t('update.ignoreSuccess'))
}

function handleRemindLater() {
  if (updateStore.remindLater()) toast.success(t('update.remindLaterSuccess'))
}

async function handleClearIgnore() {
  await updateStore.clearIgnoredVersion()
  toast.success(t('update.clearIgnoreSuccess'))
}

function openRelease() {
  if (updateStore.info?.release_url) {
    window.open(updateStore.info.release_url, '_blank')
  }
}

onMounted(() => {
  if (!updateStore.info) {
    updateStore.fetchUpdateInfo()
  }
})
</script>

<template>
  <div class="space-y-5">
    <UpdateBanner @open-dialog="updateStore.openDialog" />

    <Card>
      <CardHeader class="flex flex-row items-center justify-between space-y-0">
        <CardTitle class="text-lg">{{ t('update.title') }}</CardTitle>
        <Button variant="outline" size="sm" :disabled="updateStore.loading" @click="updateStore.fetchUpdateInfo({ force: true })">
          <RefreshCw :class="{ 'animate-spin': updateStore.loading }" />
          {{ t('update.checkNow') }}
        </Button>
      </CardHeader>

      <CardContent class="space-y-5">
        <div v-if="updateStore.info" class="grid grid-cols-1 sm:grid-cols-2 lg:grid-cols-4 gap-3">
          <div class="rounded-lg border bg-muted/30 p-3.5 space-y-1 min-w-0">
            <span class="text-xs text-muted-foreground block">{{ t('update.currentVersion') }}</span>
            <strong class="text-sm font-semibold tabular-nums">{{ updateStore.info.current_version || 'dev' }}</strong>
          </div>
          <div class="rounded-lg border bg-muted/30 p-3.5 space-y-1 min-w-0">
            <span class="text-xs text-muted-foreground block">{{ t('update.currentCommit') }}</span>
            <strong class="block truncate text-sm font-semibold font-mono" :title="updateStore.info.current_commit">{{ formatShortCommit(updateStore.info.current_commit) }}</strong>
          </div>
          <div class="rounded-lg border bg-muted/30 p-3.5 space-y-1 min-w-0">
            <span class="text-xs text-muted-foreground block">{{ t('update.currentBuildTime') }}</span>
            <strong class="text-sm font-semibold tabular-nums">{{ formatTime(updateStore.info.current_build_time) }}</strong>
          </div>
          <div class="rounded-lg border bg-muted/30 p-3.5 space-y-1 min-w-0">
            <span class="text-xs text-muted-foreground block">{{ t('update.latestVersion') }}</span>
            <strong class="text-sm font-semibold tabular-nums">{{ updateStore.info.latest_version || '-' }}</strong>
          </div>
          <div class="rounded-lg border bg-muted/30 p-3.5 space-y-1 min-w-0">
            <span class="text-xs text-muted-foreground block">{{ t('update.deployMode') }}</span>
            <strong class="text-sm font-semibold">{{ updateStore.info.deploy_mode }}</strong>
          </div>
          <div class="rounded-lg border bg-muted/30 p-3.5 space-y-1 min-w-0">
            <span class="text-xs text-muted-foreground block">{{ t('update.imageInfo') }}</span>
            <strong class="block truncate text-sm font-semibold font-mono" :title="imageReference">{{ imageReference }}</strong>
          </div>
          <div class="rounded-lg border bg-muted/30 p-3.5 space-y-1 min-w-0">
            <span class="text-xs text-muted-foreground block">{{ t('update.lastCheckTime') }}</span>
            <strong class="text-sm font-semibold tabular-nums">{{ formatTime(updateStore.info.last_check_time) }}</strong>
          </div>
          <div class="rounded-lg border bg-muted/30 p-3.5 space-y-1 min-w-0">
            <span class="text-xs text-muted-foreground block">{{ t('update.lastUpdateStatus') }}</span>
            <strong class="text-sm font-semibold">{{ updateStore.info.last_update_status || '-' }}</strong>
          </div>
        </div>

        <Alert v-if="updateStore.info?.ignored" variant="info">
          <AlertDescription>
            {{ t('update.ignoredNotice') }}
            <Button variant="ghost" size="sm" @click="handleClearIgnore">{{ t('update.clearIgnore') }}</Button>
          </AlertDescription>
        </Alert>

        <Alert v-if="updateStore.info?.deploy_mode === 'docker'" variant="info">
          <AlertDescription>
            {{ updateStore.info.image_tag === 'latest' ? t('update.dockerLatestDescription') : t('update.dockerFixedDescription') }}
          </AlertDescription>
        </Alert>

        <div class="flex flex-wrap gap-2.5">
          <Button
            v-if="updateStore.info?.deploy_mode !== 'docker'"
            :disabled="!updateStore.canRunUpdate"
            @click="handleRunUpdate"
          >
            <Loader2 v-if="updateStore.running" class="animate-spin" />
            {{ t('update.updateNow') }}
          </Button>
          <Button v-if="updateStore.hasTaskDetails" variant="outline" @click="updateStore.openDialog">
            {{ t('update.viewProgress') }}
          </Button>
          <Button variant="outline" :disabled="!updateStore.canDismissNotice" @click="handleRemindLater">{{ t('update.remindLater') }}</Button>
          <Button variant="outline" :disabled="!updateStore.canDismissNotice" @click="handleIgnore">{{ t('update.ignoreVersion') }}</Button>
          <Button v-if="updateStore.info?.release_url" variant="outline" @click="openRelease">
            <ExternalLink />
            {{ t('update.viewRelease') }}
          </Button>
        </div>

        <Card class="bg-muted/20">
          <CardHeader class="pb-2">
            <CardTitle class="text-sm">{{ t('update.releaseNotes') }}</CardTitle>
          </CardHeader>
          <CardContent>
            <pre class="m-0 whitespace-pre-wrap break-words max-h-[320px] overflow-auto text-xs font-mono leading-relaxed text-muted-foreground">{{ updateStore.info?.release_notes || '-' }}</pre>
          </CardContent>
        </Card>
      </CardContent>
    </Card>

  </div>
</template>
