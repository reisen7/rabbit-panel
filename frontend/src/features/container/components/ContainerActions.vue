<script setup lang="ts">
import { computed } from 'vue'
import {
  ChevronDown,
  Copy,
  FileCode2,
  FileText,
  FolderOpen,
  Loader2,
  Play,
  RotateCw,
  Settings,
  Square,
  Terminal,
  Trash2,
} from 'lucide-vue-next'
import { useI18n } from '@/composables/useI18n'
import { useConfirm } from '@/composables/useConfirm'
import { useContainerStore, type ContainerAction } from '../store'
import { getTargetNodeId } from '@/features/node/targetNode'
import type { ContainerInfo } from '../types'
import { Button } from '@/components/ui/button'
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuItem,
  DropdownMenuSeparator,
  DropdownMenuTrigger,
} from '@/components/ui/dropdown-menu'
import {
  Tooltip,
  TooltipContent,
  TooltipProvider,
  TooltipTrigger,
} from '@/components/ui/tooltip'

const { t } = useI18n()
const { confirm } = useConfirm()
const containerStore = useContainerStore()

const props = withDefaults(
  defineProps<{
    container: ContainerInfo
    compact?: boolean
    iconOnly?: boolean
    nodeId?: string
    nodeName?: string
  }>(),
  {
    compact: false,
  }
)

const emit = defineEmits<{
  action: [id: string, action: ContainerAction]
  logs: [id: string, name: string]
  terminal: [id: string, name: string]
  files: [id: string, name: string]
  config: [id: string, name: string]
  clone: [id: string, name: string]
  export: [id: string, name: string]
}>()

const targetNodeId = computed(() => props.nodeId ?? getTargetNodeId())
const actionLoading = computed(() => containerStore.getContainerAction(props.container.id, targetNodeId.value))
const busy = computed(() => actionLoading.value !== undefined)

function handleAction(action: ContainerAction) {
  if (!busy.value) emit('action', props.container.id, action)
}

async function confirmRemove() {
  if (busy.value) return
  const nodeId = targetNodeId.value
  const containerId = props.container.id
  const ok = await confirm({
    title: t('common.warning'),
    description: props.nodeName
      ? t('container.confirmRemoveTarget', {
        node: props.nodeName, name: props.container.name, id: containerId.slice(0, 12),
      })
      : t('container.confirmRemove'),
    confirmText: t('common.confirm'),
    cancelText: t('common.cancel'),
    destructive: true,
  })
  if (ok && nodeId === targetNodeId.value && containerId === props.container.id) {
    handleAction('remove')
  }
}

async function handleCommand(command: string) {
  if (busy.value) return
  if (command === 'remove') {
    await confirmRemove()
    return
  }

  switch (command) {
    case 'start':
    case 'stop':
    case 'restart':
      handleAction(command)
      break
    case 'logs':
      handleViewLogs()
      break
    case 'terminal':
      handleOpenTerminal()
      break
    case 'files':
      handleOpenFiles()
      break
    case 'config':
      handleOpenConfig()
      break
    case 'clone':
      handleClone()
      break
    case 'export':
      handleOpenExport()
      break
  }
}

function handleViewLogs() {
  emit('logs', props.container.id, props.container.name)
}

function handleOpenTerminal() {
  emit('terminal', props.container.id, props.container.name)
}

function handleOpenFiles() {
  emit('files', props.container.id, props.container.name)
}

function handleOpenConfig() {
  emit('config', props.container.id, props.container.name)
}

function handleClone() {
  emit('clone', props.container.id, props.container.name)
}

function handleOpenExport() {
  emit('export', props.container.id, props.container.name)
}
</script>

<template>
  <TooltipProvider>
    <div class="flex items-center justify-center">
      <!-- Compact mode: dropdown menu -->
      <DropdownMenu v-if="compact">
        <DropdownMenuTrigger as-child>
          <Button variant="outline" :size="iconOnly ? 'icon-sm' : 'sm'" :aria-label="t('common.actions')">
            <span v-if="!iconOnly">{{ t('common.actions') }}</span>
            <ChevronDown class="size-3.5" />
          </Button>
        </DropdownMenuTrigger>
        <DropdownMenuContent align="end" class="w-44">
          <DropdownMenuItem v-if="container.state !== 'running'" :disabled="busy" @select="handleCommand('start')">
            <Play />
            {{ t('container.start') }}
          </DropdownMenuItem>
          <DropdownMenuItem v-if="container.state === 'running'" :disabled="busy" @select="handleCommand('stop')">
            <Square />
            {{ t('container.stop') }}
          </DropdownMenuItem>
          <DropdownMenuItem :disabled="busy" @select="handleCommand('restart')">
            <RotateCw />
            {{ t('container.restart') }}
          </DropdownMenuItem>
          <DropdownMenuSeparator />
          <DropdownMenuItem :disabled="busy" @select="handleCommand('logs')">
            <FileText />
            {{ t('container.logs') }}
          </DropdownMenuItem>
          <DropdownMenuItem v-if="container.state === 'running'" :disabled="busy" @select="handleCommand('terminal')">
            <Terminal />
            {{ t('container.terminal') }}
          </DropdownMenuItem>
          <DropdownMenuItem v-if="container.state === 'running'" :disabled="busy" @select="handleCommand('files')">
            <FolderOpen />
            {{ t('container.files') }}
          </DropdownMenuItem>
          <DropdownMenuItem :disabled="busy" @select="handleCommand('config')">
            <Settings />
            {{ t('container.config') }}
          </DropdownMenuItem>
          <DropdownMenuItem :disabled="busy" @select="handleCommand('clone')">
            <Copy />
            {{ t('container.clone') }}
          </DropdownMenuItem>
          <DropdownMenuItem :disabled="busy" @select="handleCommand('export')">
            <FileCode2 />
            {{ t('container.exportConfig.action') }}
          </DropdownMenuItem>
          <DropdownMenuSeparator />
          <DropdownMenuItem class="text-destructive focus:text-destructive" :disabled="busy" @select="handleCommand('remove')">
            <Trash2 />
            {{ t('common.delete') }}
          </DropdownMenuItem>
        </DropdownMenuContent>
      </DropdownMenu>

      <!-- Normal mode: compact segmented icon buttons -->
      <div v-else class="inline-flex items-center rounded-md border bg-background shadow-2xs divide-x max-[1439px]:[&_button]:size-8">
        <Tooltip>
          <TooltipTrigger as-child>
            <span>
              <Button
                variant="ghost"
                size="icon"
                class="rounded-none rounded-l-md text-emerald-600 dark:text-emerald-400"
                :disabled="container.state === 'running' || busy"
                @click="handleAction('start')"
              >
                <Loader2 v-if="actionLoading === 'start'" class="animate-spin" />
                <Play v-else />
              </Button>
            </span>
          </TooltipTrigger>
          <TooltipContent>{{ t('container.start') }}</TooltipContent>
        </Tooltip>

        <Tooltip>
          <TooltipTrigger as-child>
            <span>
              <Button
                variant="ghost"
                size="icon"
                class="rounded-none text-amber-600 dark:text-amber-400"
                :disabled="container.state !== 'running' || busy"
                @click="handleAction('stop')"
              >
                <Loader2 v-if="actionLoading === 'stop'" class="animate-spin" />
                <Square v-else />
              </Button>
            </span>
          </TooltipTrigger>
          <TooltipContent>{{ t('container.stop') }}</TooltipContent>
        </Tooltip>

        <Tooltip>
          <TooltipTrigger as-child>
            <span>
              <Button
                variant="ghost"
                size="icon"
                class="rounded-none"
                :disabled="busy"
                @click="handleAction('restart')"
              >
                <Loader2 v-if="actionLoading === 'restart'" class="animate-spin" />
                <RotateCw v-else />
              </Button>
            </span>
          </TooltipTrigger>
          <TooltipContent>{{ t('container.restart') }}</TooltipContent>
        </Tooltip>

        <Tooltip>
          <TooltipTrigger as-child>
            <Button variant="ghost" size="icon" class="rounded-none" :disabled="busy" @click="handleViewLogs">
              <FileText />
            </Button>
          </TooltipTrigger>
          <TooltipContent>{{ t('container.logs') }}</TooltipContent>
        </Tooltip>

        <Tooltip>
          <TooltipTrigger as-child>
            <span>
              <Button
                variant="ghost"
                size="icon"
                class="rounded-none"
                :disabled="container.state !== 'running' || busy"
                @click="handleOpenTerminal"
              >
                <Terminal />
              </Button>
            </span>
          </TooltipTrigger>
          <TooltipContent>{{ t('container.terminal') }}</TooltipContent>
        </Tooltip>

        <Tooltip>
          <TooltipTrigger as-child>
            <span>
              <Button
                variant="ghost"
                size="icon"
                class="rounded-none"
                :disabled="container.state !== 'running' || busy"
                @click="handleOpenFiles"
              >
                <FolderOpen />
              </Button>
            </span>
          </TooltipTrigger>
          <TooltipContent>{{ t('container.files') }}</TooltipContent>
        </Tooltip>

        <Tooltip>
          <TooltipTrigger as-child>
            <Button variant="ghost" size="icon" class="rounded-none" :disabled="busy" @click="handleOpenConfig">
              <Settings />
            </Button>
          </TooltipTrigger>
          <TooltipContent>{{ t('container.config') }}</TooltipContent>
        </Tooltip>

        <Tooltip>
          <TooltipTrigger as-child>
            <Button variant="ghost" size="icon" class="rounded-none" :disabled="busy" :aria-label="t('container.clone')" @click="handleClone">
              <Copy />
            </Button>
          </TooltipTrigger>
          <TooltipContent>{{ t('container.clone') }}</TooltipContent>
        </Tooltip>

        <Tooltip>
          <TooltipTrigger as-child>
            <Button variant="ghost" size="icon" class="rounded-none" :disabled="busy" @click="handleOpenExport">
              <FileCode2 />
            </Button>
          </TooltipTrigger>
          <TooltipContent>{{ t('container.exportConfig.action') }}</TooltipContent>
        </Tooltip>

        <Tooltip>
          <TooltipTrigger as-child>
            <span>
              <Button
                variant="ghost"
                size="icon"
                class="rounded-none rounded-r-md text-destructive hover:text-destructive"
                :disabled="busy"
                @click="confirmRemove"
              >
                <Loader2 v-if="actionLoading === 'remove'" class="animate-spin" />
                <Trash2 v-else />
              </Button>
            </span>
          </TooltipTrigger>
          <TooltipContent>{{ t('common.delete') }}</TooltipContent>
        </Tooltip>
      </div>
    </div>
  </TooltipProvider>
</template>
