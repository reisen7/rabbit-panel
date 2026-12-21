import { ref } from 'vue'

const STORAGE_KEY = 'rabbit-target-node'

const targetNodeId = ref('')
try {
  targetNodeId.value = sessionStorage.getItem(STORAGE_KEY) || ''
} catch {
  targetNodeId.value = ''
}

export function getTargetNodeId(): string {
  return targetNodeId.value
}

export function setTargetNodeId(id: string): void {
  targetNodeId.value = id
  try {
    if (id) {
      sessionStorage.setItem(STORAGE_KEY, id)
    } else {
      sessionStorage.removeItem(STORAGE_KEY)
    }
  } catch {
    // ignore storage failures
  }
}

export function targetNodeHeaders(): Record<string, string> {
  return targetNodeId.value ? { 'X-Target-Node': targetNodeId.value } : {}
}

export function withTargetNode(url: string, nodeId = getTargetNodeId()): string {
  if (!nodeId) return url
  const join = url.includes('?') ? '&' : '?'
  return `${url}${join}target_node=${encodeURIComponent(nodeId)}`
}
