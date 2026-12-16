import { ref, type Ref } from 'vue'

// List requests can outlive both a refresh and an entire visit to a node (A → B → A).
export function useNodeList<T>(fallback: string) {
  const items = ref([]) as Ref<T[]>
  const loading = ref(false)
  const error = ref<string | null>(null)
  let version = 0

  function reset() {
    version++
    items.value = []
    error.value = null
    loading.value = false
  }

  async function load(read: () => Promise<T[]>) {
    const request = ++version
    loading.value = true
    error.value = null
    try {
      const result = await read()
      if (request === version) items.value = result
    } catch (e) {
      if (request === version) error.value = e instanceof Error ? e.message : fallback
    } finally {
      if (request === version) loading.value = false
    }
  }

  return { items, loading, error, reset, load }
}
