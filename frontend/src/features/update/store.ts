import { defineStore } from 'pinia'
import { computed, ref, watch } from 'vue'
import { updateApi } from './api'
import type { SystemUpdateInfo, UpdateTaskStatus } from './types'

export const useUpdateStore = defineStore('update', () => {
  const info = ref<SystemUpdateInfo | null>(null)
  const loading = ref(false)
  const running = ref(false)
  const error = ref<string | null>(null)
  const taskStatus = ref<UpdateTaskStatus | null>(null)
  const minimized = ref(false)
  const dialogOpen = ref(false)
  const bannerDismissedVersion = ref('')
  let pollingTimer: ReturnType<typeof setInterval> | null = null
  let autoHideTimer: ReturnType<typeof setTimeout> | null = null
  let updateInfoInflight: Promise<void> | null = null

  const canMinimize = computed(() => ['running', 'downloaded', 'applying'].includes(taskStatus.value?.status ?? ''))
  const hasTaskDetails = computed(() => canMinimize.value || taskStatus.value?.status === 'failed')
  const canRunUpdate = computed(() => !!info.value?.has_update && !!info.value.can_update
    && !running.value && !canMinimize.value)
  const canDismissNotice = computed(() => !!info.value?.latest_version && info.value.has_update)

  function scheduleAutoHide(): void {
    if (autoHideTimer) clearTimeout(autoHideTimer)
    autoHideTimer = setTimeout(() => {
      autoHideTimer = null
      if (dialogOpen.value || taskStatus.value?.status !== 'success') return
      minimized.value = false
      taskStatus.value = null
    }, 4000)
  }

  watch(dialogOpen, (open) => {
    if (!open && taskStatus.value?.status === 'success') scheduleAutoHide()
  })

  function openDialog() {
    minimized.value = false
    dialogOpen.value = true
  }

  const shouldShowIndicator = computed(() => {
    if (hasTaskDetails.value) {
      return true
    }
    if (!info.value) return false
    if (!info.value.has_update || info.value.ignored) return false
    return true
  })

  const shouldShowBanner = computed(() => {
    if (!shouldShowIndicator.value || !info.value) return false
    return bannerDismissedVersion.value !== info.value.latest_version
  })

  async function loadUpdateInfo(options?: { includeTaskStatus?: boolean; force?: boolean }): Promise<void> {
    try {
      const previousVersion = info.value?.latest_version || ''
      info.value = await updateApi.checkUpdate(options?.force ?? false)
      if (previousVersion !== info.value.latest_version) {
        bannerDismissedVersion.value = ''
      }
      if (options?.includeTaskStatus) {
        await fetchTaskStatus({ refreshInfoOnFinish: false })
        if (taskStatus.value?.status === 'running' || taskStatus.value?.status === 'applying') {
          startTaskPolling()
        }
      }
    } catch (e) {
      error.value = e instanceof Error ? e.message : 'Failed to check updates'
    }
  }

  async function fetchUpdateInfo(options?: { force?: boolean }): Promise<void> {
    if (updateInfoInflight) {
      return updateInfoInflight
    }
    loading.value = true
    error.value = null
    updateInfoInflight = loadUpdateInfo({ includeTaskStatus: true, force: options?.force })
      .finally(() => {
        loading.value = false
        updateInfoInflight = null
      })
    return updateInfoInflight
  }

  async function runUpdate(): Promise<string> {
    running.value = true
    try {
      const result = await updateApi.runUpdate()
      if (info.value) {
        info.value.last_update_status = 'running'
      }
      minimized.value = false
      await fetchTaskStatus()
      startTaskPolling()
      return result.message
    } finally {
      running.value = false
    }
  }

  async function applyUpdate(): Promise<string> {
    running.value = true
    try {
      const result = await updateApi.applyUpdate()
      if (info.value) {
        info.value.last_update_status = 'applying'
      }
      minimized.value = false
      await fetchTaskStatus()
      startTaskPolling()
      return result.message
    } finally {
      running.value = false
    }
  }

  async function fetchTaskStatus(options?: { refreshInfoOnFinish?: boolean }): Promise<void> {
    taskStatus.value = await updateApi.getUpdateStatus()
    if (taskStatus.value?.status === 'success' || taskStatus.value?.status === 'failed' || taskStatus.value?.status === 'downloaded') {
      stopTaskPolling()
      if (options?.refreshInfoOnFinish !== false) {
        await loadUpdateInfo()
      }
      if (taskStatus.value.status === 'success') {
        scheduleAutoHide()
      }
    }
  }

  function startTaskPolling(): void {
    stopTaskPolling()
    pollingTimer = setInterval(() => {
      fetchTaskStatus().catch(() => undefined)
    }, 2000)
  }

  function stopTaskPolling(): void {
    if (pollingTimer) {
      clearInterval(pollingTimer)
      pollingTimer = null
    }
  }

  function resetTaskState(): void {
    stopTaskPolling()
    if (autoHideTimer) {
      clearTimeout(autoHideTimer)
      autoHideTimer = null
    }
    taskStatus.value = null
    minimized.value = false
  }

  function resetAllState(): void {
    resetTaskState()
    info.value = null
    dialogOpen.value = false
    error.value = null
    loading.value = false
    running.value = false
  }

  function setMinimized(value: boolean): void {
    minimized.value = value
  }

  async function ignoreVersion(): Promise<boolean> {
    const version = info.value?.latest_version
    if (!version || !canDismissNotice.value) return false
    await updateApi.ignoreVersion(version)
    if (info.value?.latest_version === version) {
      bannerDismissedVersion.value = ''
      info.value.ignored = true
      info.value.has_update = false
      info.value.ignored_version = version
    }
    return true
  }

  async function clearIgnoredVersion(): Promise<void> {
    await updateApi.clearIgnoredVersion()
    if (info.value) {
      info.value.ignored = false
      info.value.ignored_version = ''
      if (info.value.latest_version && info.value.current_version !== info.value.latest_version) {
        info.value.has_update = true
      }
    }
    bannerDismissedVersion.value = ''
  }

  async function clearUpdateState(): Promise<void> {
    await updateApi.clearUpdateState()
    resetTaskState()
    if (info.value) {
      info.value.last_update_time = ''
      info.value.last_update_status = ''
      info.value.last_update_error = ''
    }
  }

  function remindLater(): boolean {
    const version = info.value?.latest_version
    if (!version || !canDismissNotice.value || bannerDismissedVersion.value === version) return false
    bannerDismissedVersion.value = version
    return true
  }

  return {
    info,
    loading,
    running,
    error,
    taskStatus,
    minimized,
    dialogOpen,
    openDialog,
    canMinimize,
    hasTaskDetails,
    canRunUpdate,
    canDismissNotice,
    shouldShowIndicator,
    shouldShowBanner,
    fetchUpdateInfo,
    runUpdate,
    applyUpdate,
    fetchTaskStatus,
    startTaskPolling,
    stopTaskPolling,
    resetTaskState,
    resetAllState,
    setMinimized,
    ignoreVersion,
    clearIgnoredVersion,
    clearUpdateState,
    remindLater,
  }
})
