<script setup lang="ts">
import { computed, watch, onMounted } from 'vue'
import { useRoute } from 'vue-router'
import { useAuthStore } from '@/features/auth/store'
import { useUpdateStore } from '@/features/update/store'
import { useTheme } from '@/composables/useTheme'
import { useI18n } from '@/composables/useI18n'
import ChangePasswordDialog from '@/features/auth/components/ChangePasswordDialog.vue'
import ConfirmDialog from '@/components/common/ConfirmDialog.vue'
import { Sonner } from '@/components/ui/sonner'

const route = useRoute()
const authStore = useAuthStore()
const updateStore = useUpdateStore()
const { initTheme } = useTheme()
const { initLanguage } = useI18n()

const mustChangePassword = computed(() =>
  authStore.isAuthenticated && authStore.needChangePassword && route.name !== 'login'
)

watch(
  [() => route.name, () => authStore.isAuthenticated, () => authStore.needChangePassword],
  ([name, signedIn, needsPassword]) => {
    if (!name || name === 'login' || !signedIn || needsPassword) return
    if (!updateStore.info && !updateStore.loading) {
      void updateStore.fetchUpdateInfo()
    }
  },
  { immediate: true }
)

onMounted(() => {
  initTheme()
  initLanguage()
})
</script>

<template>
  <!-- 强制改密期间只挂载弹窗，避免业务页面提前启动轮询。 -->
  <ChangePasswordDialog v-if="mustChangePassword" :model-value="true" forced />
  <router-view v-else />
  <Sonner position="top-center" rich-colors />
  <ConfirmDialog />
</template>

<style>
/* Global app styles handled in styles/index.css */
</style>
