import { getTargetNodeId } from '@/features/node/targetNode'
import { useNodeList } from '@/features/node/useNodeList'
import { useI18n } from '@/composables/useI18n'
import { defineStore } from 'pinia'
import { ref, shallowRef, computed, watch } from 'vue'
import { runComposeAction, type ComposeAction, type ActionResult } from './action'
import { composeApi } from './api'
import type { ComposeProject } from './types'

interface RunningAction {
  controller: AbortController
  action: ComposeAction
  startedAt: number
  output: string
}

function projectKey(project: string): string {
  return JSON.stringify([getTargetNodeId(), project])
}

export const useComposeStore = defineStore('compose', () => {
  const { t } = useI18n()

  // State
  const list = useNodeList<ComposeProject>('Failed to fetch projects')
  const { items: projects, loading, error } = list
  const selectedProject = ref<string | null>(null)
  const fileContent = ref<string>('')
  const fileLoading = ref(false)
  const fileSaving = ref(false)
  const fileReadFailed = ref(false)
  const envContent = ref<string>('')
  const envExists = ref(false)
  const envLoading = ref(false)
  const envSaving = ref(false)
  const envReadFailed = ref(false)
  let fileVersion = 0
  let revision: string | undefined
  let envVersion = 0
  let envRevision: string | undefined
  let sessionGeneration = 0
  let nodeVersion = 0
  let statusVersion = 0
  // Do not cancel a POST on navigation. The worker may already be writing.
  const writes = new Map<string, Promise<string | undefined>>()
  const envWrites = new Map<string, Promise<string | undefined>>()
  // The backend ties Docker execution to the request. Navigation only detaches the UI.
  const running = new Map<string, RunningAction>()
  const visibleTask = shallowRef<RunningAction>()
  const actionLoading = computed(() => !!visibleTask.value)
  const actionStartedAt = computed(() => visibleTask.value?.startedAt)
  const currentAction = computed(() => visibleTask.value?.action)
  const actionOutput = ref('')
  const actionResult = ref<ActionResult | null>(null)

  function resetProjectState(): void {
    fileVersion++
    envVersion++
    statusVersion++
    revision = undefined
    envRevision = undefined
    fileLoading.value = false
    fileSaving.value = false
    fileReadFailed.value = false
    fileContent.value = ''
    envLoading.value = false
    envSaving.value = false
    envReadFailed.value = false
    envContent.value = ''
    envExists.value = false
    const project = selectedProject.value
    visibleTask.value = project ? running.get(projectKey(project)) : undefined
    actionOutput.value = visibleTask.value?.output ?? ''
    actionResult.value = null
  }

  watch(selectedProject, resetProjectState, { flush: 'sync' })

  // Search state
  const searchQuery = ref('')

  // Getters

  /**
   * Filter projects by search query
   */
  const filteredProjects = computed(() => {
    if (!searchQuery.value) {
      return projects.value
    }
    const query = searchQuery.value.toLowerCase()
    return projects.value.filter((p) => p.name.toLowerCase().includes(query))
  })

  /**
   * Get currently selected project details
   */
  const currentProject = computed(() => {
    if (!selectedProject.value) return null
    return projects.value.find((p) => p.name === selectedProject.value) || null
  })

  // Actions

  function prepareNodeSwitch(): void {
    nodeVersion++
    list.reset()
    if (selectedProject.value === null) resetProjectState()
    else selectedProject.value = null
  }

  function resetSession(): void {
    sessionGeneration++
    // Unlike navigation, logout also stops detached deployments' streams and recovery timers.
    for (const task of running.values()) task.controller.abort()
    running.clear()
    writes.clear()
    envWrites.clear()
    searchQuery.value = ''
    prepareNodeSwitch()
  }

  function fetchProjects(): Promise<void> {
    return list.load(() => composeApi.list())
  }

  async function createProject(name: string): Promise<boolean> {
    const node = nodeVersion
    await composeApi.create(name)
    if (node !== nodeVersion) return false
    await fetchProjects()
    if (node !== nodeVersion) return false
    selectedProject.value = name
    await loadFileContent(name)
    if (node !== nodeVersion) return false
    await loadEnvContent(name).catch(() => undefined)
    return node === nodeVersion
  }

  async function deleteProject(project: string): Promise<boolean> {
    const key = projectKey(project)
    if (writes.has(key) || running.has(key)) return false
    const node = nodeVersion
    await composeApi.delete(project)
    if (node !== nodeVersion) return false
    if (selectedProject.value === project) selectedProject.value = null
    await fetchProjects()
    return node === nodeVersion
  }

  /**
   * Load docker-compose.yml file content for a project
   * @param project Project name
   */
  async function loadFileContent(project: string): Promise<void> {
    if (fileSaving.value || project !== selectedProject.value) return
    const version = ++fileVersion
    fileLoading.value = true
    try {
      const pending = writes.get(projectKey(project))
      if (pending) await pending.catch(() => undefined)
      if (version !== fileVersion) return
      const file = await composeApi.getFile(project)
      if (version !== fileVersion) return
      revision = file.revision
      fileContent.value = file.content
      fileReadFailed.value = false
    } catch (error) {
      if (version !== fileVersion) return
      fileReadFailed.value = true
      throw error
    } finally {
      if (version === fileVersion) fileLoading.value = false
    }
  }

  async function saveFileContent(project: string, content: string): Promise<boolean> {
    if (project !== selectedProject.value || fileLoading.value || fileReadFailed.value) return false
    const key = projectKey(project)
    if (writes.has(key) || running.has(key)) return false
    const version = fileVersion
    fileSaving.value = true
    const write = composeApi.saveFile(project, content, { revision, content: fileContent.value })
    writes.set(key, write)
    try {
      const nextRevision = await write
      if (version !== fileVersion) return false
      revision = nextRevision
      fileContent.value = content
      return true
    } catch (error) {
      if (version !== fileVersion) return false
      throw error
    } finally {
      if (writes.get(key) === write) writes.delete(key)
      if (version === fileVersion) fileSaving.value = false
    }
  }

  /**
   * Load .env file content for a project
   */
  async function loadEnvContent(project: string): Promise<void> {
    if (envSaving.value || project !== selectedProject.value) return
    const version = ++envVersion
    envLoading.value = true
    try {
      const pending = envWrites.get(projectKey(project))
      if (pending) await pending.catch(() => undefined)
      if (version !== envVersion) return
      const file = await composeApi.getEnvFile(project)
      if (version !== envVersion) return
      envRevision = file.revision
      envContent.value = file.content
      envExists.value = file.exists
      envReadFailed.value = false
    } catch (error) {
      if (version !== envVersion) return
      envReadFailed.value = true
      throw error
    } finally {
      if (version === envVersion) envLoading.value = false
    }
  }

  async function saveEnvContent(project: string, content: string): Promise<boolean> {
    if (project !== selectedProject.value || envLoading.value || envReadFailed.value) return false
    const key = projectKey(project)
    if (envWrites.has(key) || running.has(key)) return false
    const version = envVersion
    envSaving.value = true
    const write = composeApi.saveEnvFile(project, content, { revision: envRevision, content: envContent.value })
    envWrites.set(key, write)
    try {
      const nextRevision = await write
      if (version !== envVersion) return false
      envRevision = nextRevision
      envContent.value = content
      envExists.value = true
      return true
    } catch (error) {
      if (version !== envVersion) return false
      throw error
    } finally {
      if (envWrites.get(key) === write) envWrites.delete(key)
      if (version === envVersion) envSaving.value = false
    }
  }

  /**
   * Get project status with container details
   * @param project Project name
   */
  async function fetchProjectStatus(project: string): Promise<ComposeProject> {
    const version = ++statusVersion
    const status = await composeApi.status(project)
    if (version !== statusVersion) return status
    // Update project in list
    const index = projects.value.findIndex((p) => p.name === project)
    if (index !== -1) {
      projects.value[index] = status
    }
    return status
  }

  async function executeAction(project: string, action: ComposeAction): Promise<void> {
    if (project !== selectedProject.value) return
    const targetNode = getTargetNodeId()
    const key = projectKey(project)
    if (running.has(key) || writes.has(key)) return

    const generation = sessionGeneration
    const controller = new AbortController()
    const task = { action, startedAt: Date.now(), output: '', controller }
    running.set(key, task)
    visibleTask.value = task
    clearOutput()

    const syncOutput = (output: string) => {
      if (generation !== sessionGeneration) return
      task.output = output
      if (visibleTask.value === task) actionOutput.value = output
    }
    const appendLine = (line: string) => syncOutput(task.output + line + '\n')
    const result = await runComposeAction(project, action, controller.signal, appendLine, {
      startedAt: task.startedAt,
      targetNode,
      syncOutput,
      onReconnecting: () => appendLine(t('compose.actionReconnecting')),
    })
    controller.abort()
    if (generation !== sessionGeneration) return
    running.delete(key)
    if (visibleTask.value !== task) return
    visibleTask.value = undefined
    actionResult.value = result
    if (!result) return
    // A status refresh failure must not change the already confirmed action result.
    try {
      await fetchProjectStatus(project)
    } catch {
      // The request interceptor reports this separately.
    }
  }

  async function selectProject(project: string | null): Promise<void> {
    selectedProject.value = project
    if (!project) return
    const node = nodeVersion
    try {
      await Promise.all([
        loadFileContent(project),
        loadEnvContent(project).catch(() => undefined),
      ])
      if (node === nodeVersion && selectedProject.value === project) await fetchProjectStatus(project)
    } catch {
      // The editor exposes failed reads; Axios reports status errors.
    }
  }

  /**
   * Set search query
   * @param query Search string
   */
  function setSearch(query: string): void {
    searchQuery.value = query
  }

  /**
   * Clear action output
   */
  function clearOutput(): void {
    if (visibleTask.value) visibleTask.value.output = ''
    actionResult.value = null
    actionOutput.value = ''
  }

  return {
    // State
    projects,
    loading,
    error,
    selectedProject,
    fileContent,
    fileLoading,
    fileSaving,
    fileReadFailed,
    envContent,
    envExists,
    envLoading,
    envSaving,
    envReadFailed,
    actionResult,
    actionLoading,
    actionStartedAt,
    currentAction,
    actionOutput,
    searchQuery,
    // Getters
    filteredProjects,
    currentProject,
    // Actions
    prepareNodeSwitch,
    resetSession,
    fetchProjects,
    createProject,
    deleteProject,
    loadFileContent,
    saveFileContent,
    loadEnvContent,
    saveEnvContent,
    fetchProjectStatus,
    executeAction,
    selectProject,
    setSearch,
    clearOutput,
  }
})
