<script setup lang="ts">
import { computed, onMounted, onUnmounted, ref, watch } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import {
  Bell,
  Bot,
  Box,
  CalendarClock,
  ChevronsLeft,
  ChevronsRight,
  ClipboardList,
  Cpu,
  HardDrive,
  Image as ImageIcon,
  KeyRound,
  Layers,
  LogOut,
  Menu,
  Monitor,
  Moon,
  Building2,
  Network,
  Search,
  Settings,
  ShieldCheck,
  Sun,
  User,
} from 'lucide-vue-next'
import { useAuthStore } from '@/features/auth/store'
import { getTargetNodeId } from '@/features/node/targetNode'
import { useImageStore } from '@/features/image/store'
import { useNodesStore } from '@/features/node/store'
import { useContainerStore } from '@/features/container/store'
import { useNetworkStore } from '@/features/network/store'
import { useVolumeStore } from '@/features/volume/store'
import { useComposeStore } from '@/features/compose/store'
import { useRegistryStore } from '@/features/registry/store'
import { useTheme } from '@/composables/useTheme'
import { useI18n } from '@/composables/useI18n'
import { useToast } from '@/composables/useToast'
import { useConfirm } from '@/composables/useConfirm'
import { useUpdateStore } from '@/features/update/store'
import SystemMonitor from '@/features/dashboard/components/SystemMonitor.vue'
import ChangePasswordDialog from '@/features/auth/components/ChangePasswordDialog.vue'
import TwoFactorDialog from '@/features/auth/components/TwoFactorDialog.vue'
import SettingsDialog from '@/layouts/components/SettingsDialog.vue'
import CommandPalette from '@/layouts/components/CommandPalette.vue'
import { isCommandPaletteShortcut, type CommandItem } from '@/layouts/components/commandPalette'
import AuditLogDialog from '@/features/audit/components/AuditLogDialog.vue'
import AgentChatFloat from '@/features/agent/components/AgentChatFloat.vue'
import ImageSearchFloat from '@/features/image/components/ImageSearchFloat.vue'
import UpdateDialog from '@/features/update/components/UpdateDialog.vue'
import ContainerCreateTaskFloat from '@/features/container/components/ContainerCreateTaskFloat.vue'
import { Avatar, AvatarFallback } from '@/components/ui/avatar'
import { Badge } from '@/components/ui/badge'
import { Button } from '@/components/ui/button'
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuItem,
  DropdownMenuSeparator,
  DropdownMenuTrigger,
} from '@/components/ui/dropdown-menu'
import {
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from '@/components/ui/select'
import {
  Sheet,
  SheetContent,
} from '@/components/ui/sheet'
import {
  Tooltip,
  TooltipContent,
  TooltipProvider,
  TooltipTrigger,
} from '@/components/ui/tooltip'
import mikuLight from '@/assets/miku-light.svg'
import mikuDark from '@/assets/miku-dark.svg'

const route = useRoute()
const router = useRouter()
const authStore = useAuthStore()
const nodesStore = useNodesStore()
const imageStore = useImageStore()
const containerStore = useContainerStore()
const networkStore = useNetworkStore()
const volumeStore = useVolumeStore()
const composeStore = useComposeStore()
const registryStore = useRegistryStore()
const updateStore = useUpdateStore()
const { theme, toggleTheme } = useTheme()
const { language, t, setLanguage } = useI18n()
const toast = useToast()
const { confirm } = useConfirm()

const logoSrc = computed(() => (theme.value === 'dark' ? mikuDark : mikuLight))
const windowWidth = ref(window.innerWidth)
const isMobile = computed(() => windowWidth.value < 768)
const isCollapse = ref(false)
const drawerVisible = ref(false)
const showPasswordDialog = ref(false)
const showTwoFactorDialog = ref(false)
const showSettingsDialog = ref(false)
const showAuditDialog = ref(false)
const showCommandPalette = ref(false)
const isUpdating = computed(() => ['running', 'applying'].includes(updateStore.taskStatus?.status ?? ''))
const updateProgressText = computed(() => {
  if (!isUpdating.value) return ''
  if (!updateStore.taskStatus?.progress_known) return '...'
  return `${updateStore.taskStatus?.progress ?? 0}%`
})
const showUpdateDot = computed(() => updateStore.shouldShowIndicator && !isUpdating.value)

const themeTooltip = computed(() =>
  theme.value === 'dark' ? t('header.lightMode') : t('header.darkMode')
)

const languageOptions = [
  { label: '简体中文', value: 'zh-CN' as const },
  { label: 'English', value: 'en-US' as const },
]

const menuItems = computed(() => [
  { index: '/', icon: Monitor, title: t('sideNav.dashboard') },
  { index: '/containers', icon: Box, title: t('sideNav.containers') },
  { index: '/images', icon: ImageIcon, title: t('sideNav.images') },
  { index: '/networks', icon: Network, title: t('sideNav.networks') },
  { index: '/volumes', icon: HardDrive, title: t('sideNav.volumes') },
  { index: '/compose', icon: Layers, title: t('sideNav.compose') },
  { index: '/schedules', icon: CalendarClock, title: t('sideNav.schedules') },
  { index: '/nodes', icon: Cpu, title: t('sideNav.nodes') },
  { index: '/registry', icon: Building2, title: t('sideNav.registry') },
  { index: '/docker-config', icon: Settings, title: t('sideNav.dockerConfig') },
  { index: '/settings/agent', icon: Bot, title: t('sideNav.agentSettings') },
])

function isActiveMenu(index: string) {
  return index === '/' ? route.path === '/' : route.path.startsWith(index)
}

function handleResize() {
  windowWidth.value = window.innerWidth
  if (!isMobile.value) {
    drawerVisible.value = false
  }
}

function handleMenuSelect(index: string) {
  router.push(index)
  if (isMobile.value) {
    drawerVisible.value = false
  }
}

async function handleLogout() {
  const ok = await confirm({
    title: t('common.confirm'),
    description: `${t('auth.logout')}?`,
    confirmText: t('common.confirm'),
    cancelText: t('common.cancel'),
  })
  if (!ok) return
  const result = await authStore.logout()
  if (!result.ok) {
    toast.error(t('auth.logoutFailed'))
    return
  }
  nodesStore.stopPolling(true)
  toast.success(t('auth.logoutSuccess'))
  router.push('/login')
}

function handleLanguageChange(lang: 'zh-CN' | 'en-US') {
  setLanguage(lang)
}

function handleChangePassword() {
  showPasswordDialog.value = true
  if (isMobile.value) {
    drawerVisible.value = false
  }
}

function handleOpenSettings() {
  showSettingsDialog.value = true
  if (isMobile.value) {
    drawerVisible.value = false
  }
}

function handleOpenUpdate() {
  if (isMobile.value) drawerVisible.value = false
  updateStore.openDialog()
}

function openGitHub() {
  window.open('https://github.com/reisen7/rabbit-panel', '_blank')
}

function toggleDrawer() {
  drawerVisible.value = !drawerVisible.value
}

function handleGlobalKeydown(event: KeyboardEvent) {
  if (!isCommandPaletteShortcut(event)) return
  event.preventDefault()
  showCommandPalette.value = !showCommandPalette.value
}

const commandItems = computed<CommandItem[]>(() => {
  const items: CommandItem[] = menuItems.value.map((item) => ({
    id: `page:${item.index}`,
    group: 'pages',
    title: item.title,
    subtitle: item.index,
    keywords: [item.index],
    run: () => { void router.push(item.index) },
  }))

  items.push({
    id: 'page:/settings/update',
    group: 'pages',
    title: t('sideNav.updateSettings'),
    subtitle: '/settings/update',
    keywords: ['update', 'upgrade', '/settings/update'],
    run: () => { void router.push('/settings/update') },
  })

  for (const container of containerStore.containers) {
    items.push({
      id: `container:${container.id}`,
      group: 'containers',
      title: container.name,
      subtitle: container.image,
      keywords: [container.image, container.id, container.state, container.status],
      badge: container.state,
      run: () => {
        containerStore.setSearch(container.name)
        void router.push('/containers')
      },
    })
  }

  for (const project of composeStore.projects) {
    items.push({
      id: `compose:${project.name}`,
      group: 'compose',
      title: project.name,
      subtitle: project.status,
      keywords: [project.status],
      run: () => {
        void router.push({ name: 'compose', query: { project: project.name } })
      },
    })
  }

  if (nodesStore.isMasterMode && nodesStore.nodes.length > 1) {
    for (const node of nodesStore.nodes) {
      const online = node.status === 'online'
      items.push({
        id: `node:${node.id}`,
        group: 'nodes',
        title: node.name,
        subtitle: `${node.mode} · ${node.address}`,
        keywords: [node.mode, node.address, node.status, node.id],
        badge: online ? t('commandPalette.status.online') : t('commandPalette.status.offline'),
        disabled: !online,
        run: () => nodesStore.setCurrentNode(node.id),
      })
    }
  }

  items.push(
    {
      id: 'action:theme',
      group: 'actions',
      title: t('commandPalette.actions.toggleTheme'),
      keywords: ['theme', 'dark', 'light'],
      run: toggleTheme,
    },
    {
      id: 'action:language',
      group: 'actions',
      title: t('commandPalette.actions.switchLanguage'),
      subtitle: language.value === 'zh-CN' ? 'English' : '简体中文',
      keywords: ['language', 'locale', 'i18n'],
      run: () => setLanguage(language.value === 'zh-CN' ? 'en-US' : 'zh-CN'),
    },
    {
      id: 'action:portMap',
      group: 'actions',
      title: t('commandPalette.actions.portMap'),
      keywords: ['port', 'ports', 'mapping', 'port map'],
      run: () => { void router.push('/containers?ports=1') },
    },
    {
      id: 'action:audit',
      group: 'actions',
      title: t('commandPalette.actions.auditLog'),
      keywords: ['audit', 'log'],
      run: () => { showAuditDialog.value = true },
    },
    {
      id: 'action:settings',
      group: 'actions',
      title: t('commandPalette.actions.settings'),
      keywords: ['settings', 'preferences'],
      run: handleOpenSettings,
    },
    {
      id: 'action:update',
      group: 'actions',
      title: t('commandPalette.actions.checkUpdates'),
      keywords: ['update', 'upgrade', 'version'],
      run: handleOpenUpdate,
    },
  )

  return items
})

const selectedNodeId = computed({
  get: () => nodesStore.currentNodeId,
  set: (id: string) => nodesStore.setCurrentNode(id),
})

const currentNodeName = computed(() => {
  return nodesStore.nodes.find((node) => node.id === nodesStore.currentNodeId)?.name || t('node.master')
})

watch(
  getTargetNodeId,
  () => {
    imageStore.prepareNodeSwitch()
    containerStore.prepareNodeSwitch()
    networkStore.prepareNodeSwitch()
    volumeStore.prepareNodeSwitch()
    composeStore.prepareNodeSwitch()
    registryStore.prepareNodeSwitch()
    // Own the node-switch refresh even when the container page is not mounted.
    void containerStore.fetchContainers()
    networkStore.fetchNetworks()
    volumeStore.fetchVolumes()
    composeStore.fetchProjects()
    registryStore.fetchRegistries()
  },
  { flush: 'sync' }
)

watch(
  () => nodesStore.fellBackToMaster,
  (fellBack) => {
    if (!fellBack) return
    toast.warning(t('node.nodeOfflineSwitched'))
    nodesStore.acknowledgeFallback()
  }
)

onMounted(() => {
  window.addEventListener('resize', handleResize)
  window.addEventListener('keydown', handleGlobalKeydown)
  nodesStore.startPolling()
})

onUnmounted(() => {
  window.removeEventListener('resize', handleResize)
  window.removeEventListener('keydown', handleGlobalKeydown)
  nodesStore.stopPolling()
})
</script>

<template>
  <TooltipProvider>
    <div class="h-screen flex overflow-hidden bg-background text-foreground">
      <!-- Desktop Sidebar -->
      <aside
        v-if="!isMobile"
        class="shrink-0 bg-sidebar text-sidebar-foreground border-r border-sidebar-border flex flex-col transition-[width] duration-200"
        :class="isCollapse ? 'w-16' : 'w-[var(--rp-sidebar-width,220px)]'"
      >
        <div class="h-14 flex items-center justify-center px-4 border-b border-sidebar-border shrink-0">
          <img :src="logoSrc" alt="Logo" class="size-7 shrink-0" />
          <span v-show="!isCollapse" class="ml-2.5 text-sm font-semibold tracking-tight whitespace-nowrap">
            Rabbit Panel
          </span>
        </div>

        <nav class="flex-1 overflow-y-auto p-2 space-y-1">
          <template v-for="item in menuItems" :key="item.index">
            <Tooltip v-if="isCollapse">
              <TooltipTrigger as-child>
                <Button variant="plain"
                  type="button"
                  class="w-full h-9 flex items-center justify-center rounded-md transition-colors cursor-pointer"
                  :class="isActiveMenu(item.index)
                    ? 'bg-sidebar-accent text-sidebar-accent-foreground font-medium shadow-2xs'
                    : 'text-muted-foreground hover:bg-sidebar-accent/60 hover:text-sidebar-foreground'"
                  @click="handleMenuSelect(item.index)"
                >
                  <component :is="item.icon" class="size-4 shrink-0" />
                </Button>
              </TooltipTrigger>
              <TooltipContent side="right">{{ item.title }}</TooltipContent>
            </Tooltip>
            <Button variant="plain"
              v-else
              type="button"
              class="w-full h-9 px-3 flex items-center gap-2.5 rounded-md text-sm whitespace-nowrap transition-colors cursor-pointer"
              :class="isActiveMenu(item.index)
                ? 'bg-sidebar-accent text-sidebar-accent-foreground font-medium shadow-2xs'
                : 'text-muted-foreground hover:bg-sidebar-accent/60 hover:text-sidebar-foreground'"
              @click="handleMenuSelect(item.index)"
            >
              <component :is="item.icon" class="size-4 shrink-0" />
              <span class="truncate">{{ item.title }}</span>
            </Button>
          </template>
        </nav>

        <div
          v-if="nodesStore.isMasterMode"
          class="border-t border-sidebar-border"
          :class="isCollapse ? 'flex justify-center py-2.5' : 'p-3 space-y-1.5'"
        >
          <template v-if="!isCollapse">
            <div class="text-[11px] font-medium text-muted-foreground">{{ t('node.switchNode') }}</div>
            <Select v-model="selectedNodeId">
              <SelectTrigger size="sm" class="w-full bg-background">
                <SelectValue />
              </SelectTrigger>
              <SelectContent>
                <SelectItem
                  v-for="node in nodesStore.nodes"
                  :key="node.id"
                  :value="node.id"
                  :disabled="node.status !== 'online'"
                >
                  {{ node.name }}
                </SelectItem>
              </SelectContent>
            </Select>
          </template>
          <Tooltip v-else>
            <TooltipTrigger as-child>
              <Button variant="plain"
                type="button"
                class="p-1.5 rounded-md text-muted-foreground hover:bg-sidebar-accent hover:text-sidebar-foreground transition-colors"
                @click="isCollapse = false"
              >
                <Cpu class="size-4" />
              </Button>
            </TooltipTrigger>
            <TooltipContent side="right">{{ currentNodeName }}</TooltipContent>
          </Tooltip>
        </div>

        <Button variant="plain"
          type="button"
          class="h-11 flex items-center justify-center border-t border-sidebar-border text-muted-foreground hover:bg-sidebar-accent/60 hover:text-sidebar-foreground transition-colors cursor-pointer"
          :aria-label="t('header.toggleSidebar')"
          @click="isCollapse = !isCollapse"
        >
          <ChevronsRight v-if="isCollapse" class="size-4" />
          <ChevronsLeft v-else class="size-4" />
        </Button>
      </aside>

      <!-- Mobile Drawer -->
      <Sheet v-model:open="drawerVisible">
        <SheetContent side="left" class="w-[280px] p-0 flex flex-col bg-sidebar text-sidebar-foreground">
          <div class="h-14 flex items-center px-5 border-b border-sidebar-border shrink-0">
            <img :src="logoSrc" alt="Logo" class="size-7" />
            <span class="ml-2.5 text-base font-semibold tracking-tight">Rabbit Panel</span>
          </div>

          <nav class="flex-1 overflow-y-auto p-2.5 space-y-1">
            <Button variant="plain"
              v-for="item in menuItems"
              :key="item.index"
              type="button"
              class="w-full h-10 px-3 flex items-center gap-3 rounded-md text-sm transition-colors cursor-pointer"
              :class="isActiveMenu(item.index)
                ? 'bg-sidebar-accent text-sidebar-accent-foreground font-medium'
                : 'text-muted-foreground hover:bg-sidebar-accent/60 hover:text-sidebar-foreground'"
              @click="handleMenuSelect(item.index)"
            >
              <component :is="item.icon" class="size-4 shrink-0" />
              <span>{{ item.title }}</span>
            </Button>
          </nav>

          <div v-if="nodesStore.isMasterMode" class="px-4 py-3 border-t border-sidebar-border space-y-1.5">
            <div class="text-xs text-muted-foreground">{{ t('node.switchNode') }}</div>
            <Select v-model="selectedNodeId">
              <SelectTrigger size="sm" class="w-full bg-background">
                <SelectValue />
              </SelectTrigger>
              <SelectContent>
                <SelectItem
                  v-for="node in nodesStore.nodes"
                  :key="node.id"
                  :value="node.id"
                  :disabled="node.status !== 'online'"
                >
                  {{ node.name }}
                </SelectItem>
              </SelectContent>
            </Select>
          </div>

          <div class="p-4 border-t border-sidebar-border space-y-3">
            <div class="flex items-center gap-3">
              <Avatar class="size-9">
                <AvatarFallback><User class="size-4" /></AvatarFallback>
              </Avatar>
              <span class="text-sm font-medium">{{ authStore.username }}</span>
            </div>

            <div class="flex flex-col gap-1">
              <Button variant="ghost" size="sm" class="justify-start" @click="handleOpenSettings">
                <Settings />
                {{ t('settings.pageSettings') }}
              </Button>
              <Button variant="ghost" size="sm" class="justify-start" @click="drawerVisible = false; showAuditDialog = true">
                <ClipboardList />
                {{ t('audit.title') }}
              </Button>
              <Button variant="ghost" size="sm" class="justify-start" @click="handleOpenUpdate">
                <Bell />
                {{ t('update.title') }}
              </Button>
              <Button variant="ghost" size="sm" class="justify-start" @click="handleChangePassword">
                <KeyRound />
                {{ t('header.changePassword') }}
              </Button>
              <Button variant="ghost" size="sm" class="justify-start" @click="drawerVisible = false; showTwoFactorDialog = true">
                <ShieldCheck />
                {{ t('auth.totp.title') }}
              </Button>
              <Button
                variant="ghost"
                size="sm"
                class="justify-start text-destructive hover:text-destructive"
                @click="handleLogout"
              >
                <LogOut />
                {{ t('nav.logout') }}
              </Button>
            </div>
          </div>
        </SheetContent>
      </Sheet>

      <!-- Main Body -->
      <div class="flex-1 flex flex-col min-w-0">
        <header class="h-14 shrink-0 flex items-center justify-between gap-3 px-3 md:px-5 border-b bg-background/95 backdrop-blur supports-[backdrop-filter]:bg-background/60">
          <div class="flex items-center gap-2 lg:gap-2.5 min-w-0 flex-1 overflow-hidden">
            <Button v-if="isMobile" variant="outline" size="icon-sm" class="shrink-0" :aria-label="t('header.openMenu')" @click="toggleDrawer">
              <Menu />
            </Button>
            <SystemMonitor />
            <Select v-if="nodesStore.isMasterMode" v-model="selectedNodeId">
              <SelectTrigger size="sm" class="hidden lg:flex w-[124px] xl:w-[148px] shrink-0">
                <SelectValue class="truncate" />
              </SelectTrigger>
              <SelectContent>
                <SelectItem
                  v-for="node in nodesStore.nodes"
                  :key="node.id"
                  :value="node.id"
                  :disabled="node.status !== 'online'"
                >
                  {{ node.name }}
                </SelectItem>
              </SelectContent>
            </Select>
            <Badge
              variant="outline"
              class="hidden sm:inline-flex shrink-0 whitespace-nowrap max-w-[116px] truncate rounded-full font-mono text-xs"
              :title="updateStore.info?.current_version || 'dev'"
            >
              {{ updateStore.info?.current_version || 'dev' }}
            </Badge>
            <Button
              variant="outline"
              size="sm"
              class="h-8 shrink-0 gap-1.5 rounded-full px-2.5 text-xs text-muted-foreground hover:text-foreground"
              :aria-label="t('commandPalette.triggerAria')"
              @click="showCommandPalette = true"
            >
              <Search class="size-3.5" />
              <span class="hidden md:inline">{{ t('commandPalette.trigger') }}</span>
              <kbd class="hidden sm:inline-flex h-5 items-center rounded border bg-muted px-1.5 font-mono text-[10px] font-medium text-muted-foreground">
                Ctrl K
              </kbd>
            </Button>
          </div>

          <div class="flex items-center gap-1.5 shrink-0">
            <Tooltip>
              <TooltipTrigger as-child>
                <Button variant="outline" size="icon-sm" class="rounded-full" aria-label="GitHub" @click="openGitHub">
                  <svg class="size-4" viewBox="0 0 16 16" fill="currentColor">
                    <path d="M8 0C3.58 0 0 3.58 0 8c0 3.54 2.29 6.53 5.47 7.59.4.07.55-.17.55-.38 0-.19-.01-.82-.01-1.49-2.01.37-2.53-.49-2.69-.94-.09-.23-.48-.94-.82-1.13-.28-.15-.68-.52-.01-.53.63-.01 1.08.58 1.23.82.72 1.21 1.87.87 2.33.66.07-.52.28-.87.51-1.07-1.78-.2-3.64-.89-3.64-3.95 0-.87.31-1.59.82-2.15-.08-.2-.36-1.02.08-2.12 0 0 .67-.21 2.2.82.64-.18 1.32-.27 2-.27.68 0 1.36.09 2 .27 1.53-1.04 2.2-.82 2.2-.82.44 1.1.16 1.92.08 2.12.51.56.82 1.27.82 2.15 0 3.07-1.87 3.75-3.65 3.95.29.25.54.73.54 1.48 0 1.07-.01 1.93-.01 2.2 0 .21.15.46.55.38A8.013 8.013 0 0016 8c0-4.42-3.58-8-8-8z" />
                  </svg>
                </Button>
              </TooltipTrigger>
              <TooltipContent>GitHub</TooltipContent>
            </Tooltip>

            <Tooltip>
              <TooltipTrigger as-child>
                <span class="relative inline-flex">
                  <Button
                    variant="outline"
                    size="icon-sm"
                    class="rounded-full"
                    :class="{ 'ring-2 ring-primary/40 text-primary': isUpdating }"
                    :aria-label="t('update.title')"
                    @click="updateStore.openDialog"
                  >
                    <Bell />
                  </Button>
                  <span
                    v-if="updateProgressText"
                    class="absolute -top-1.5 -right-2 px-1 text-[10px] leading-3.5 rounded-full bg-primary text-primary-foreground font-mono"
                  >
                    {{ updateProgressText }}
                  </span>
                  <span
                    v-else-if="showUpdateDot"
                    class="absolute top-0 right-0 size-2 rounded-full bg-destructive ring-2 ring-background"
                  />
                </span>
              </TooltipTrigger>
              <TooltipContent>{{ t('update.title') }}</TooltipContent>
            </Tooltip>

            <Tooltip>
              <TooltipTrigger as-child>
                <Button variant="outline" size="icon-sm" class="rounded-full" :aria-label="themeTooltip" @click="toggleTheme">
                  <Sun v-if="theme === 'dark'" />
                  <Moon v-else />
                </Button>
              </TooltipTrigger>
              <TooltipContent>{{ themeTooltip }}</TooltipContent>
            </Tooltip>

            <DropdownMenu>
              <DropdownMenuTrigger as-child>
                <Button variant="outline" size="icon-sm" class="rounded-full" :aria-label="t('commandPalette.actions.switchLanguage')">
                  <span class="text-xs font-semibold">{{ language === 'zh-CN' ? '中' : 'En' }}</span>
                </Button>
              </DropdownMenuTrigger>
              <DropdownMenuContent align="end">
                <DropdownMenuItem
                  v-for="opt in languageOptions"
                  :key="opt.value"
                  :class="{ 'font-semibold text-primary': language === opt.value }"
                  @click="handleLanguageChange(opt.value)"
                >
                  {{ opt.label }}
                </DropdownMenuItem>
              </DropdownMenuContent>
            </DropdownMenu>

            <DropdownMenu v-if="!isMobile">
              <DropdownMenuTrigger as-child>
                <Button variant="plain"
                  type="button"
                  class="flex items-center gap-2 rounded-md px-2 py-1 hover:bg-accent transition-colors cursor-pointer"
                >
                  <Avatar class="size-7">
                    <AvatarFallback><User class="size-3.5" /></AvatarFallback>
                  </Avatar>
                  <span class="text-sm font-medium">{{ authStore.username }}</span>
                </Button>
              </DropdownMenuTrigger>
              <DropdownMenuContent align="end" class="w-48">
                <DropdownMenuItem @click="updateStore.openDialog">
                  <Bell />
                  {{ t('update.title') }}
                </DropdownMenuItem>
                <DropdownMenuItem @click="handleOpenSettings">
                  <Settings />
                  {{ t('settings.pageSettings') }}
                </DropdownMenuItem>
                <DropdownMenuItem @click="showAuditDialog = true">
                  <ClipboardList />
                  {{ t('audit.title') }}
                </DropdownMenuItem>
                <DropdownMenuItem @click="handleChangePassword">
                  <KeyRound />
                  {{ t('header.changePassword') }}
                </DropdownMenuItem>
                <DropdownMenuItem @click="showTwoFactorDialog = true">
                  <ShieldCheck />
                  {{ t('auth.totp.title') }}
                </DropdownMenuItem>
                <DropdownMenuSeparator />
                <DropdownMenuItem class="text-destructive focus:text-destructive" @click="handleLogout">
                  <LogOut />
                  {{ t('nav.logout') }}
                </DropdownMenuItem>
              </DropdownMenuContent>
            </DropdownMenu>
          </div>
        </header>

        <main class="flex-1 overflow-y-auto bg-muted/20 p-4 md:p-6">
          <router-view />
        </main>
      </div>
    </div>
  </TooltipProvider>

  <CommandPalette v-model:open="showCommandPalette" :items="commandItems" />
  <ChangePasswordDialog v-model="showPasswordDialog" />
  <TwoFactorDialog v-model="showTwoFactorDialog" />
  <SettingsDialog v-model="showSettingsDialog" />
  <AuditLogDialog v-model="showAuditDialog" />
  <UpdateDialog v-model="updateStore.dialogOpen" />
  <AgentChatFloat />
  <ImageSearchFloat />
  <ContainerCreateTaskFloat />
</template>
