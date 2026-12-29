import { defineStore } from 'pinia'
import { computed, ref, shallowRef } from 'vue'
import { containerApi } from './api'
import { getTargetNodeId } from '@/features/node/targetNode'
import { useNodesStore } from '@/features/node/store'
import { isAbortError } from '@/utils/sse'
import { toast } from '@/composables/useToast'
import { useI18n } from '@/composables/useI18n'
import type { CreateContainerRequest } from './types'

export interface ContainerCreateForm {
  image: string
  name: string
  restart: string
  network: string
  ports: Array<{ host: string; container: string }>
  volumes: Array<{ host: string; container: string; readOnly?: boolean }>
  envs: Array<{ key: string; value: string }>
}

export interface ContainerCreateTargetNode {
  nodeId: string
  nodeName?: string
}

export const useContainerCreateStore = defineStore('containerCreate', () => {
  const { t } = useI18n()

  const status = ref<'idle' | 'running' | 'success' | 'error' | 'cancelled'>('idle')
  const activeController = shallowRef<AbortController | null>(null)
  const loading = computed(() => activeController.value !== null)
  const isStreaming = loading
  const errorMessage = ref('')
  // null means unbound; an empty ID explicitly targets the local node.
  const targetNodeId = ref<string | null>(null)
  const targetNodeName = ref('')
  const streamLogs = ref<Array<{ type: string; message: string }>>([])
  const minimized = ref(false)
  const restorePending = ref(false)
  const createdSignal = ref(0)
  const lastForm = ref<ContainerCreateForm | null>(null)
  const pendingPrefill = ref<ContainerCreateForm | null>(null)
  const pendingTargetNode = ref<ContainerCreateTargetNode | null>(null)
  const prefillSeq = ref(0)
  let sessionGeneration = 0

  const hasTaskState = computed(() => loading.value || streamLogs.value.length > 0)
  const latestLogLine = computed(() => {
    if (streamLogs.value.length === 0) return t('container.output')
    return streamLogs.value[streamLogs.value.length - 1]?.message || t('container.output')
  })

  function bindTargetNode(explicit?: ContainerCreateTargetNode | null): string {
    if (explicit) {
      const nodes = useNodesStore()
      targetNodeId.value = explicit.nodeId
      targetNodeName.value = explicit.nodeName || nodes.getNodeById(explicit.nodeId || nodes.currentNodeId)?.name || explicit.nodeId || t('node.master')
      return explicit.nodeId
    }
    if (targetNodeId.value !== null) return targetNodeId.value
    const id = getTargetNodeId()
    const nodes = useNodesStore()
    targetNodeId.value = id
    targetNodeName.value = nodes.getNodeById(id || nodes.currentNodeId)?.name || id || t('node.master')
    return id
  }

  function recordFailure(message: string): void {
    if (status.value === 'error') return
    status.value = 'error'
    errorMessage.value = message
    streamLogs.value.push({ type: 'error', message })
    toast.error(message)
  }

  async function start(form: ContainerCreateForm, payload: CreateContainerRequest): Promise<void> {
    if (activeController.value) return
    const generation = sessionGeneration
    const nodeId = bindTargetNode()
    const controller = new AbortController()
    activeController.value = controller
    lastForm.value = JSON.parse(JSON.stringify(form)) as ContainerCreateForm
    status.value = 'running'
    errorMessage.value = ''
    streamLogs.value = []

    try {
      const result = await containerApi.createStream(
        payload,
        (entry) => {
          if (sessionGeneration !== generation || activeController.value !== controller) return
          if (entry.type === 'error') recordFailure(entry.message || t('container.createFailed'))
          else streamLogs.value.push(entry)
        },
        controller.signal,
        nodeId,
      )
      if (sessionGeneration !== generation || activeController.value !== controller || errorMessage.value) return
      if (!result.container_id) {
        recordFailure(t('container.createUnconfirmed'))
        return
      }
      status.value = 'success'
      toast.success(t('container.createSuccess'))
      createdSignal.value++
    } catch (error: unknown) {
      if (sessionGeneration !== generation || activeController.value !== controller) return
      if (isAbortError(error)) {
        cancel()
        return
      }
      if ((error as { handled?: boolean } | null)?.handled) {
        reset()
        return
      }
      recordFailure(error instanceof Error && error.message ? error.message : t('container.createFailed'))
    } finally {
      if (activeController.value === controller) activeController.value = null
    }
  }

  function cancel(): void {
    const controller = activeController.value
    if (!controller) return
    activeController.value = null
    controller.abort()
    status.value = 'cancelled'
    errorMessage.value = ''
    streamLogs.value.push({ type: 'error', message: t('container.createCancelled') })
  }

  function minimize(): void {
    minimized.value = true
  }

  function restore(): void {
    minimized.value = false
    restorePending.value = true
  }

  function consumeRestore(): boolean {
    const pending = restorePending.value
    restorePending.value = false
    return pending
  }

  function requestPrefill(form: ContainerCreateForm, target?: ContainerCreateTargetNode | null): void {
    pendingPrefill.value = JSON.parse(JSON.stringify(form)) as ContainerCreateForm
    pendingTargetNode.value = target ? { nodeId: target.nodeId, nodeName: target.nodeName } : null
    prefillSeq.value++
  }

  function consumePrefill(): ContainerCreateForm | null {
    const pending = pendingPrefill.value
    pendingPrefill.value = null
    return pending
  }

  function consumePrefillTarget(): ContainerCreateTargetNode | null {
    const target = pendingTargetNode.value
    pendingTargetNode.value = null
    return target
  }

  function resetSession(): void {
    sessionGeneration++
    const controller = activeController.value
    activeController.value = null
    controller?.abort()
    status.value = 'idle'
    errorMessage.value = ''
    streamLogs.value = []
    minimized.value = false
    restorePending.value = false
    lastForm.value = null
    pendingPrefill.value = null
    pendingTargetNode.value = null
    targetNodeId.value = null
    targetNodeName.value = ''
  }

  function reset(): void {
    if (loading.value) return
    status.value = 'idle'
    errorMessage.value = ''
    streamLogs.value = []
    minimized.value = false
    restorePending.value = false
    lastForm.value = null
    targetNodeId.value = null
    targetNodeName.value = ''
  }

  return {
    status,
    errorMessage,
    targetNodeId,
    targetNodeName,
    loading,
    isStreaming,
    streamLogs,
    minimized,
    restorePending,
    createdSignal,
    lastForm,
    pendingPrefill,
    prefillSeq,
    hasTaskState,
    latestLogLine,
    bindTargetNode,
    start,
    cancel,
    minimize,
    restore,
    consumeRestore,
    requestPrefill,
    consumePrefill,
    consumePrefillTarget,
    reset,
    resetSession,
  }
})
