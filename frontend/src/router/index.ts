import { createRouter, createWebHistory, type RouteLocationNormalized } from 'vue-router'
import { useAuthStore } from '@/features/auth/store'

declare module 'vue-router' {
  interface RouteMeta {
    requiresAuth?: boolean
    title?: string
  }
}

const router = createRouter({
  history: createWebHistory(),
  routes: [
    {
      path: '/login',
      name: 'login',
      component: () => import('@/features/auth/Login.vue'),
      meta: {
        requiresAuth: false,
        title: 'Login',
      },
    },
    {
      path: '/',
      component: () => import('@/layouts/MainLayout.vue'),
      meta: {
        requiresAuth: true,
      },
      children: [
        { path: '', name: 'dashboard', component: () => import('@/features/dashboard/Dashboard.vue'), meta: { title: 'Dashboard' } },
        { path: 'containers', name: 'containers', component: () => import('@/features/container/Containers.vue'), meta: { title: 'Containers' } },
        { path: 'images', name: 'images', component: () => import('@/features/image/Images.vue'), meta: { title: 'Images' } },
        { path: 'networks', name: 'networks', component: () => import('@/features/network/Networks.vue'), meta: { title: 'Networks' } },
        { path: 'compose', name: 'compose', component: () => import('@/features/compose/Compose.vue'), meta: { title: 'Compose' } },
        { path: 'schedules', name: 'schedules', component: () => import('@/features/schedule/Schedules.vue'), meta: { title: 'Scheduled tasks' } },
        { path: 'nodes', name: 'nodes', component: () => import('@/features/node/Nodes.vue'), meta: { title: 'Nodes' } },
        { path: 'volumes', name: 'volumes', component: () => import('@/features/volume/Volumes.vue'), meta: { title: 'Volumes' } },
        { path: 'registry', name: 'registry', component: () => import('@/features/registry/Registry.vue'), meta: { title: 'Registry' } },
        { path: 'docker-config', name: 'dockerConfig', component: () => import('@/features/docker/DockerConfig.vue'), meta: { title: 'Docker Config' } },
        { path: 'agent', name: 'agent', component: () => import('@/features/agent/AgentChat.vue'), meta: { title: 'Agent' } },
        { path: 'settings/agent', name: 'agentSettings', component: () => import('@/features/agent/AgentSettings.vue'), meta: { title: 'Agent Settings' } },
        { path: 'settings/notify', name: 'notifySettings', redirect: { name: 'schedules', query: { notify: '1' } } },
        { path: 'settings/update', name: 'updateSettings', component: () => import('@/features/update/UpdateSettings.vue'), meta: { title: 'Update' } },
      ],
    },
  ],
})

router.beforeEach(async (to: RouteLocationNormalized) => {
  const authStore = useAuthStore()

  // 页面刷新后内存中的会话状态为空，首次导航先向服务端确认 cookie 会话
  if (!authStore.authChecked) {
    await authStore.checkAuth()
  }

  const requiresAuth = to.matched.some(record => record.meta.requiresAuth !== false)

  if (!requiresAuth || to.meta.requiresAuth === false) {
    if (to.name === 'login' && authStore.isAuthenticated) {
      return { name: 'dashboard' }
    }
    return true
  }

  if (!authStore.isAuthenticated) {
    return {
      name: 'login',
      query: { redirect: to.fullPath },
    }
  }

  return true
})

router.afterEach((to: RouteLocationNormalized) => {
  const title = to.meta.title
  document.title = title ? `${title} - Rabbit Panel` : 'Rabbit Panel'
})

export default router
