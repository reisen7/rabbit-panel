<script setup lang="ts">
import { useI18n } from '@/composables/useI18n'
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from '@/components/ui/select'
import { useContainerStore } from '../store'

const { t, language } = useI18n()
const store = useContainerStore()
</script>

<template>
  <Select
    :key="`node-${language}`"
    :model-value="store.nodeFilter === null ? 'all' : `node:${store.nodeFilter}`"
    @update:model-value="value => { store.nodeFilter = String(value).startsWith('node:') ? String(value).slice(5) : null; store.setPage(1) }"
  >
    <SelectTrigger class="min-w-0 w-full sm:w-44 bg-background [&_[data-slot=select-value]]:min-w-0 [&_[data-slot=select-value]]:truncate" :aria-label="t('container.filterNode')">
      <SelectValue class="min-w-0 overflow-hidden" />
    </SelectTrigger>
    <SelectContent>
      <SelectItem value="all">{{ t('container.allNodes') }}</SelectItem>
      <SelectItem v-for="node in store.overviewNodes" :key="node.node_id" :value="`node:${node.mode === 'master' ? '' : node.node_id}`">
        <span class="block max-w-44 truncate" :title="node.node_name || node.node_id">{{ node.node_name || node.node_id }}</span>
      </SelectItem>
    </SelectContent>
  </Select>
  <Select
    :key="`image-${language}`"
    :model-value="store.imageFilter === null ? 'all' : `image:${store.imageFilter}`"
    @update:model-value="value => { store.imageFilter = String(value).startsWith('image:') ? String(value).slice(6) : null; store.setPage(1) }"
  >
    <SelectTrigger class="min-w-0 w-full sm:w-52 bg-background" :aria-label="t('container.filterImage')">
      <SelectValue class="min-w-0 overflow-hidden" />
    </SelectTrigger>
    <SelectContent>
      <SelectItem value="all">{{ t('container.allImages') }}</SelectItem>
      <SelectItem v-for="image in store.overviewImages" :key="image" :value="`image:${image}`">
        <span class="block max-w-48 truncate" :title="image">{{ image }}</span>
      </SelectItem>
    </SelectContent>
  </Select>
</template>
