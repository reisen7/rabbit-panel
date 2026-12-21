<script setup lang="ts">
import { Button } from '@/components/ui/button'
import { X } from 'lucide-vue-next'
import { useRouter } from 'vue-router'
import { useI18n } from '@/composables/useI18n'
import { useContainerCreateStore } from '../createStore'

const { t } = useI18n()
const router = useRouter()
const store = useContainerCreateStore()

async function handleCardClick() {
  await router.push({ name: 'containers' })
  if (router.currentRoute.value.name === 'containers' && store.minimized) store.restore()
}

function handleClose() {
  if (store.loading || store.isStreaming) {
    store.cancel()
    return
  }
  store.reset()
}
</script>

<template>
  <transition name="fade">
    <div
      v-if="store.minimized && store.hasTaskState"
      class="fixed right-6 bottom-24 z-50 w-90 rounded-xl border bg-popover text-popover-foreground p-4 pr-10 shadow-xl cursor-pointer"
      @click="handleCardClick"
    >
      <Button variant="plain"
        type="button"
        class="absolute top-2.5 right-2.5 size-6 rounded-full bg-muted flex items-center justify-center hover:bg-accent"
        :aria-label="t('common.close')"
        @click.stop="handleClose"
      >
        <X class="size-3.5" />
      </Button>
      <div class="flex items-center justify-between gap-3 mb-1.5 text-sm">
        <strong>{{ t('container.create') }}</strong>
        <span class="text-xs text-muted-foreground">
          {{ store.isStreaming ? t('container.building') : store.status === 'error' ? t('container.createFailed') : '' }}
        </span>
      </div>
      <div class="mb-1 text-xs text-muted-foreground">{{ t('container.createTarget', { node: store.targetNodeName }) }}</div>
      <div class="truncate font-mono text-xs" :class="store.errorMessage ? 'text-destructive' : 'text-muted-foreground'">
        {{ store.errorMessage || store.latestLogLine }}
      </div>
    </div>
  </transition>
</template>

<style scoped>
.fade-enter-active,
.fade-leave-active {
  transition: opacity 0.2s ease;
}
.fade-enter-from,
.fade-leave-to {
  opacity: 0;
}
</style>
