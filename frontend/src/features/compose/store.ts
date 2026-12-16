import { useNodeList } from '@/features/node/useNodeList'
import { defineStore } from 'pinia'
import { ref, computed, watch } from 'vue'
import { runComposeAction, type ComposeAction, type ActionResult } from './action'
import { composeApi } from './api'
import type { ComposeProject } from './types'

/**
 * Compose store
 * Manages Docker Compose projects state
 */
export const useComposeStore = defineStore('compose', () => {
  // State
  const list = useNodeList<ComposeProject>('Failed to fetch projects')
  const { items: projects, loading, error } = list
  const selectedProject = ref<string | null>(null)
  const fileContent = ref<string>('')
  const fileLoading = ref(false)
  const fileSaving = ref(false)
  const fileReadFailed = ref(false)
  let fileVersion = 0
  let revision: string | undefined
  let nodeVersion = 0
  let statusVersion = 0
  // Do not cancel a POST on navigation. The worker may already be writing.
  const writes = new Map<string, Promise<string | undefined>>()
  const actionLoading = ref(false)
  const actionOutput = ref('')
  const actionResult = ref<ActionResult | null>(null)
  let actionController: AbortController | null = null

  watch(selectedProject, () => {
    fileVersion++
    statusVersion++
    revision = undefined
    fileLoading.value = false
    fileSaving.value = false
    fileReadFailed.value = false
    fileContent.value = ''
    actionController?.abort()
    actionController = null
    actionLoading.value = false
    clearOutput()
  }, { flush: 'sync' })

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
    statusVersion++
    list.reset()
    selectedProject.value = null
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
    return node === nodeVersion
  }

  async function deleteProject(project: string): Promise<boolean> {
    if (writes.has(project)) return false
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
      const pending = writes.get(project)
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
    if (project !== selectedProject.value || fileLoading.value || fileReadFailed.value || writes.has(project)) return false
    const version = fileVersion
    fileSaving.value = true
    const write = composeApi.saveFile(project, content, { revision, content: fileContent.value })
    writes.set(project, write)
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
      writes.delete(project)
      if (version === fileVersion) fileSaving.value = false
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
    if (project !== selectedProject.value || actionLoading.value || fileSaving.value) return
    const controller = new AbortController()
    actionController = controller
    actionLoading.value = true
    clearOutput()
    const result = await runComposeAction(project, action, controller.signal, line => {
      if (!controller.signal.aborted) actionOutput.value += line + '\n'
    })
    if (controller.signal.aborted) return
    controller.abort()
    actionController = null
    actionLoading.value = false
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
      await loadFileContent(project)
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
    actionResult,
    actionLoading,
    actionOutput,
    searchQuery,
    // Getters
    filteredProjects,
    currentProject,
    // Actions
    prepareNodeSwitch,
    fetchProjects,
    createProject,
    deleteProject,
    loadFileContent,
    saveFileContent,
    fetchProjectStatus,
    executeAction,
    selectProject,
    setSearch,
    clearOutput,
  }
})
