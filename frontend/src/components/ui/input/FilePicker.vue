<script setup lang="ts">
import { ref } from 'vue'

defineProps<{ accept?: string }>()
const emit = defineEmits<{ select: [file: File] }>()
const input = ref<HTMLInputElement>()

function onChange() {
  const file = input.value?.files?.[0]
  if (!input.value || !file) return
  // Allow choosing the same file again, including after a failed upload.
  input.value.value = ''
  emit('select', file)
}

defineExpose({ open: () => input.value?.click() })
</script>

<template>
  <input ref="input" type="file" hidden :accept="accept" @change="onChange" />
</template>
