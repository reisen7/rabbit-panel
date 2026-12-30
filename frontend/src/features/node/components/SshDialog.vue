<script setup lang="ts">
import { ref, computed, watch, onBeforeUnmount, nextTick } from 'vue'
import { AlertTriangle, ArrowLeft, Folder, Loader2, TerminalSquare, Trash2, X, XCircle } from 'lucide-vue-next'
import { Terminal } from '@xterm/xterm'
import { FitAddon } from '@xterm/addon-fit'
import { WebLinksAddon } from '@xterm/addon-web-links'
import '@xterm/xterm/css/xterm.css'
import { toast } from 'vue-sonner'
import { useI18n } from '@/composables/useI18n'
import { sshApi, type SshCredential, type SshConnParams, type SshKnownHost } from '../sshApi'
import { SSH_HOST_KEY_MISMATCH_CLOSE_CODE, parseHostKeyMismatchCloseReason, type SshHostKeyMismatch } from '../sshKnownHosts'
import SshFileExplorer from './SshFileExplorer.vue'
import type { NodeInfo } from '../types'
import { Button } from '@/components/ui/button'
import { Checkbox } from '@/components/ui/checkbox'
import { Input } from '@/components/ui/input'
import { Label } from '@/components/ui/label'
import {
  Dialog,
  DialogClose,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from '@/components/ui/dialog'
import {
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from '@/components/ui/select'
import {
  AlertDialog,
  AlertDialogAction,
  AlertDialogCancel,
  AlertDialogContent,
  AlertDialogDescription,
  AlertDialogFooter,
  AlertDialogHeader,
  AlertDialogTitle,
} from '@/components/ui/alert-dialog'

type ConnectionStatus = 'idle' | 'connecting' | 'connected' | 'disconnected' | 'error'

interface ConnectPayload {
  type: 'connect'
  credential_id?: number
  host?: string
  port?: number
  username?: string
  password?: string
  cols: number
  rows: number
}

interface ActiveSession {
  readonly host: string
  readonly port: number
  readonly username: string
  readonly password: string
  readonly credentialId: number | null
}

const props = defineProps<{
  visible: boolean
  node: NodeInfo | null
}>()

const emit = defineEmits<{
  'update:visible': [value: boolean]
}>()

const { t } = useI18n()

const dialogVisible = computed({
  get: () => props.visible,
  set: (value) => {
    if (!value) invalidateSession()
    emit('update:visible', value)
  },
})

// ---- 连接表单 ----
const view = ref<'form' | 'terminal'>('form')
const host = ref('')
const port = ref<number>(22)
const username = ref('root')
const password = ref('')
const saveCredential = ref(false)
const connecting = ref(false)

const credentials = ref<SshCredential[]>([])
const selectedCredentialId = ref<string>('none')
const deleteConfirmOpen = ref(false)
const deleting = ref(false)
const activeSession = ref<ActiveSession | null>(null)
let sessionSeq = 0
let lastPayload: ConnectPayload | null = null
let connectStatusTimer: ReturnType<typeof setTimeout> | null = null

function isCurrentSession(seq: number): boolean {
  return seq === sessionSeq && props.visible
}

const selectedCredential = computed(() =>
  credentials.value.find((c) => String(c.id) === selectedCredentialId.value) ?? null
)

const canConnect = computed(() => {
  if (selectedCredential.value) return true
  return host.value.trim() !== '' && username.value.trim() !== ''
})

function defaultHost(): string {
  const addr = props.node?.address ?? ''
  const h = addr.split(':')[0] ?? ''
  // Master 地址常是 127.0.0.1（容器内回环），用浏览器访问的主机名更靠谱
  if (h === '127.0.0.1' || h === 'localhost' || h === '') {
    return window.location.hostname
  }
  return h
}

async function loadCredentials(nodeId: string, seq: number) {
  try {
    const list = await sshApi.listCredentials(nodeId)
    if (isCurrentSession(seq)) credentials.value = list
  } catch {
    // The session started with an empty list; the interceptor reports the error.
  }
}

function handleCredentialChange(value: unknown) {
  if (connecting.value) return
  selectedCredentialId.value = String(value)
  const cred = selectedCredential.value
  if (cred) {
    host.value = cred.host
    port.value = cred.port
    username.value = cred.username
    password.value = ''
  }
}

async function handleDeleteCredential() {
  const cred = selectedCredential.value
  if (!cred) return
  const seq = sessionSeq
  deleting.value = true
  try {
    await sshApi.deleteCredential(cred.id)
    if (!isCurrentSession(seq)) return
    credentials.value = credentials.value.filter((c) => c.id !== cred.id)
    selectedCredentialId.value = 'none'
    toast.success(t('ssh.credentialDeleted'))
  } catch {
    // request.ts 已弹错
  } finally {
    if (isCurrentSession(seq)) {
      deleting.value = false
      deleteConfirmOpen.value = false
    }
  }
}

// ---- 终端 ----
const terminalRef = ref<HTMLElement | null>(null)
let terminal: Terminal | null = null
let fitAddon: FitAddon | null = null
let ws: WebSocket | null = null
let resizeObserver: ResizeObserver | null = null

const connectionStatus = ref<ConnectionStatus>('idle')
const errorMessage = ref('')
const activeTab = ref<'terminal' | 'files'>('terminal')
const knownHosts = ref<SshKnownHost[]>([])
const knownHostsOpen = ref(false)
const loadingKnownHosts = ref(false)
const deletingHost = ref(false)
const terminalMismatch = ref<SshHostKeyMismatch | null>(null)
const sftpMismatch = ref<SshHostKeyMismatch | null>(null)
const fileExplorer = ref<InstanceType<typeof SshFileExplorer>>()
type HostAddress = Pick<SshKnownHost, 'host' | 'port'>
const resetTarget = ref<{ address: HostAddress; retry?: 'terminal' | 'files'; detail?: string }>()
const resetConfirmOpen = ref(false)

function normalizeHostAddress(rawHost: string, rawPort: number): HostAddress {
  let value = rawHost.trim()
  let normalizedPort = rawPort || 22
  if (value.startsWith('[')) {
    const end = value.indexOf(']')
    if (end > 0) {
      const suffix = value.slice(end + 1)
      if (suffix.startsWith(':') && /^\d+$/.test(suffix.slice(1))) normalizedPort = Number(suffix.slice(1))
      value = value.slice(1, end)
    }
  } else {
    const colon = value.lastIndexOf(':')
    if (colon > 0 && value.indexOf(':') === colon && /^\d+$/.test(value.slice(colon + 1))) {
      normalizedPort = Number(value.slice(colon + 1))
      value = value.slice(0, colon)
    }
  }
  return { host: value, port: normalizedPort }
}

const currentHostAddress = computed<HostAddress>(() => {
  const session = activeSession.value
  if (session) return { host: session.host, port: session.port }
  const cred = selectedCredential.value
  if (cred) return { host: cred.host, port: cred.port }
  return normalizeHostAddress(host.value, port.value || 22)
})

const sessionLabel = computed(() => {
  const session = activeSession.value
  if (session) return `${session.username}@${session.host}:${session.port}`
  const address = currentHostAddress.value
  return `${username.value.trim()}@${address.host}:${address.port}`
})

async function loadKnownHosts() {
  const seq = sessionSeq
  if (!isCurrentSession(seq)) return
  loadingKnownHosts.value = true
  try {
    const list = await sshApi.listKnownHosts()
    if (isCurrentSession(seq)) knownHosts.value = list
  } catch {
    // Reported by the request interceptor.
  } finally {
    if (isCurrentSession(seq)) loadingKnownHosts.value = false
  }
}

function toggleKnownHosts() {
  knownHostsOpen.value = !knownHostsOpen.value
  if (knownHostsOpen.value) void loadKnownHosts()
}

function confirmHostReset(address: HostAddress, retry?: 'terminal' | 'files', detail?: string) {
  resetTarget.value = { address, retry, detail }
  resetConfirmOpen.value = true
}

async function resetHostKey() {
  const target = resetTarget.value
  if (!target || deletingHost.value) return
  const payload = lastPayload
  const seq = sessionSeq
  deletingHost.value = true
  try {
    await sshApi.deleteKnownHost(target.address.host, target.address.port)
    if (!isCurrentSession(seq)) return
    if (payload === lastPayload) {
      if (target.retry === 'terminal') reconnect()
      if (target.retry === 'files') {
        sftpMismatch.value = null
        // Refresh the directory; never replay a failed mutation.
        await fileExplorer.value?.fetchFiles()
      }
    }
    if (isCurrentSession(seq)) await loadKnownHosts()
  } catch {
    // Reported by the request interceptor.
  } finally {
    if (isCurrentSession(seq)) {
      deletingHost.value = false
      resetConfirmOpen.value = false
    }
  }
}

// SFTP 与终端共用同一份冻结会话参数（凭证ID 或表单明文参数）。
const sftpConn = computed<SshConnParams>(() => {
  const session = activeSession.value
  if (session) {
    if (session.credentialId !== null) return { credential_id: session.credentialId }
    return {
      host: session.host,
      port: session.port,
      username: session.username,
      password: session.password,
    }
  }
  const cred = selectedCredential.value
  if (cred) return { credential_id: cred.id }
  const address = currentHostAddress.value
  return {
    host: address.host,
    port: address.port,
    username: username.value.trim(),
    password: password.value,
  }
})

const statusText = computed(() => {
  switch (connectionStatus.value) {
    case 'connecting':
      return t('ssh.connecting')
    case 'disconnected':
      return t('ssh.disconnected')
    case 'error':
      return errorMessage.value || t('ssh.connectFailed')
    default:
      return ''
  }
})

function initTerminal() {
  if (!terminalRef.value) return

  terminal = new Terminal({
    cursorBlink: true,
    cursorStyle: 'block',
    fontSize: 14,
    fontFamily: 'Menlo, Monaco, "Courier New", monospace',
    theme: {
      background: '#1e1e1e',
      foreground: '#d4d4d4',
      cursor: '#d4d4d4',
      cursorAccent: '#1e1e1e',
      selectionBackground: '#264f78',
      black: '#000000',
      red: '#cd3131',
      green: '#0dbc79',
      yellow: '#e5e510',
      blue: '#2472c8',
      magenta: '#bc3fbc',
      cyan: '#11a8cd',
      white: '#e5e5e5',
      brightBlack: '#666666',
      brightRed: '#f14c4c',
      brightGreen: '#23d18b',
      brightYellow: '#f5f543',
      brightBlue: '#3b8eea',
      brightMagenta: '#d670d6',
      brightCyan: '#29b8db',
      brightWhite: '#e5e5e5',
    },
    allowProposedApi: true,
  })

  fitAddon = new FitAddon()
  terminal.loadAddon(fitAddon)
  terminal.loadAddon(new WebLinksAddon())
  terminal.open(terminalRef.value)
  fitAddon.fit()

  terminal.onData((data) => {
    if (ws && ws.readyState === WebSocket.OPEN) ws.send(data)
  })
  terminal.onResize(({ cols, rows }) => {
    if (ws && ws.readyState === WebSocket.OPEN) {
      ws.send(JSON.stringify({ type: 'resize', cols, rows }))
    }
  })

  resizeObserver = new ResizeObserver(() => fitAddon?.fit())
  resizeObserver.observe(terminalRef.value)
}

function createActiveSession(): ActiveSession {
  const cred = selectedCredential.value
  if (cred) {
    return Object.freeze({
      host: cred.host,
      port: cred.port,
      username: cred.username,
      password: '',
      credentialId: cred.id,
    })
  }
  const address = normalizeHostAddress(host.value, port.value || 22)
  return Object.freeze({
    host: address.host,
    port: address.port,
    username: username.value.trim(),
    password: password.value,
    credentialId: null,
  })
}

function buildPayload(session: ActiveSession, cols: number, rows: number): ConnectPayload {
  const base: ConnectPayload = { type: 'connect', cols, rows }
  if (session.credentialId !== null) {
    base.credential_id = session.credentialId
  } else {
    base.host = session.host
    base.port = session.port
    base.username = session.username
    base.password = session.password
  }
  return base
}

function disposeTerminal() {
  if (resizeObserver) {
    resizeObserver.disconnect()
    resizeObserver = null
  }
  if (terminal) {
    terminal.dispose()
    terminal = null
  }
  fitAddon = null
}

function openSocket(payload: ConnectPayload) {
  disconnect()
  connectionStatus.value = 'connecting'
  errorMessage.value = ''
  terminalMismatch.value = null

  const socket = new WebSocket(sshApi.getTerminalWsUrl())
  socket.binaryType = 'arraybuffer'
  ws = socket
  socket.onopen = () => {
    if (ws !== socket) return
    socket.send(JSON.stringify(payload))
    // SSH 握手期间保持 connecting，等首条输出或一段时间后再认为已连接
    connectStatusTimer = setTimeout(() => {
      connectStatusTimer = null
      if (ws === socket && connectionStatus.value === 'connecting') {
        connectionStatus.value = 'connected'
        terminal?.focus()
      }
    }, 1200)
  }
  socket.onmessage = (event) => {
    if (ws !== socket) return
    const data: unknown = event.data
    if (data instanceof ArrayBuffer || Object.prototype.toString.call(data) === '[object ArrayBuffer]') {
      terminal?.write(new Uint8Array(data as ArrayBuffer))
    } else if (ArrayBuffer.isView(data)) {
      terminal?.write(new Uint8Array(data.buffer, data.byteOffset, data.byteLength))
    } else if (data instanceof Blob) {
      data.arrayBuffer().then((buffer) => {
        if (ws === socket) terminal?.write(new Uint8Array(buffer))
      })
    } else if (typeof data === 'string') {
      terminal?.write(data)
    }
  }
  socket.onerror = () => {
    if (ws !== socket) return
    errorMessage.value = t('ssh.connectFailed')
    connectionStatus.value = 'error'
  }
  socket.onclose = (event) => {
    if (ws !== socket) return
    if (connectStatusTimer) {
      clearTimeout(connectStatusTimer)
      connectStatusTimer = null
    }
    if (event.code === SSH_HOST_KEY_MISMATCH_CLOSE_CODE) {
      terminalMismatch.value = parseHostKeyMismatchCloseReason(event.reason)
        ?? { ...currentHostAddress.value, message: t('ssh.hostKeyChanged') }
      errorMessage.value = t('ssh.hostKeyChanged')
      connectionStatus.value = 'error'
      return
    }
    if (connectionStatus.value === 'connected' || connectionStatus.value === 'connecting') {
      connectionStatus.value = 'disconnected'
    }
    if (!event.wasClean && connectionStatus.value !== 'error') {
      errorMessage.value = t('ssh.disconnected')
      connectionStatus.value = 'disconnected'
    }
  }
}

async function handleConnect() {
  const seq = sessionSeq
  if (!isCurrentSession(seq) || view.value !== 'form' || !canConnect.value || connecting.value) return
  // Freeze all connection parameters before any async credential save so later form
  // edits cannot desync the terminal, title or SFTP explorer.
  const session = createActiveSession()
  activeSession.value = session
  const initialPayload = buildPayload(session, 80, 24)
  connecting.value = true
  try {
    // 需要保存凭证时先落库（不影响本次连接，仍用冻结表单里的密码直连）
    if (saveCredential.value && session.credentialId === null && props.node) {
      try {
        const saved = await sshApi.saveCredential({
          node_id: props.node.id,
          host: session.host,
          port: session.port,
          username: session.username,
          password: session.password,
        })
        if (!isCurrentSession(seq)) return
        const idx = credentials.value.findIndex((c) => c.id === saved.id)
        if (idx >= 0) {
          credentials.value[idx] = saved
        } else {
          credentials.value.unshift(saved)
        }
        toast.success(t('ssh.credentialSaved'))
      } catch {
        // 保存失败不阻断连接，request.ts 已提示
      }
    }
    if (!isCurrentSession(seq)) return
    view.value = 'terminal'
    await nextTick()
    if (!isCurrentSession(seq)) return
    if (!terminal) initTerminal()
    fitAddon?.fit()
    const cols = terminal?.cols ?? 80
    const rows = terminal?.rows ?? 24
    lastPayload = { ...initialPayload, cols, rows }
    openSocket(lastPayload)
  } finally {
    if (isCurrentSession(seq)) connecting.value = false
  }
}

function disconnect() {
  if (connectStatusTimer) {
    clearTimeout(connectStatusTimer)
    connectStatusTimer = null
  }
  if (ws) {
    const oldWs = ws
    ws = null
    oldWs.onopen = null
    oldWs.onmessage = null
    oldWs.onerror = null
    oldWs.onclose = null
    oldWs.close()
  }
}

function reconnect() {
  if (view.value !== 'terminal' || !lastPayload) return
  disconnect()
  terminal?.clear()
  openSocket(lastPayload)
}

function backToForm() {
  disconnect()
  // view 切回 form 会经 v-if 卸载 terminalRef DOM，必须同步销毁旧终端实例，
  // 否则下次重连时 if (!terminal) 跳过初始化，终端挂载在已脱离的旧节点上导致黑屏。
  disposeTerminal()
  lastPayload = null
  activeSession.value = null
  view.value = 'form'
  terminalMismatch.value = null
  sftpMismatch.value = null
  activeTab.value = 'terminal'
  connectionStatus.value = 'idle'
  errorMessage.value = ''
}

function invalidateSession() {
  sessionSeq++
  backToForm()
  lastPayload = null
  connecting.value = false
  credentials.value = []
  selectedCredentialId.value = 'none'
  password.value = ''
  saveCredential.value = false
  deleteConfirmOpen.value = false
  deleting.value = false
  knownHosts.value = []
  knownHostsOpen.value = false
  loadingKnownHosts.value = false
  deletingHost.value = false
  resetTarget.value = undefined
  resetConfirmOpen.value = false
}

watch(
  [() => props.visible, () => props.node?.id],
  ([visible, nodeId]) => {
    invalidateSession()
    if (!visible) return
    host.value = defaultHost()
    port.value = 22
    username.value = 'root'
    if (nodeId) void loadCredentials(nodeId, sessionSeq)
  },
  { immediate: true, flush: 'sync' },
)

onBeforeUnmount(invalidateSession)
</script>

<template>
  <Dialog v-model:open="dialogVisible">
    <DialogContent
      :class="view === 'terminal' ? 'sm:max-w-[85vw] max-w-[1100px] p-0 overflow-hidden gap-0' : 'sm:max-w-[440px]'"
      :show-close-button="view !== 'terminal'"
      @interact-outside.prevent
      @escape-key-down.prevent
    >
      <!-- ===== 连接表单 ===== -->
      <template v-if="view === 'form'">
        <DialogHeader>
          <DialogTitle>{{ t('ssh.title') }} — {{ node?.name }}</DialogTitle>
          <DialogDescription>{{ t('ssh.description') }}</DialogDescription>
        </DialogHeader>

        <div class="space-y-4 py-1">
          <!-- 已保存用户 -->
          <div class="space-y-1.5">
            <Label>{{ t('ssh.savedUsers') }}</Label>
            <div class="flex items-center gap-2">
              <Select
                :model-value="selectedCredentialId"
                @update:model-value="handleCredentialChange"
              >
                <SelectTrigger class="flex-1 bg-background">
                  <SelectValue :placeholder="t('ssh.selectCredential')" />
                </SelectTrigger>
                <SelectContent>
                  <SelectItem value="none">{{ t('ssh.noCredential') }}</SelectItem>
                  <SelectItem v-for="c in credentials" :key="c.id" :value="String(c.id)">
                    {{ c.username }}@{{ c.host }}:{{ c.port }}
                  </SelectItem>
                </SelectContent>
              </Select>
              <Button
                v-if="selectedCredential"
                variant="outline"
                size="icon"
                :title="t('ssh.deleteCredential')"
                :disabled="deleting"
                @click="deleteConfirmOpen = true"
              >
                <Trash2 class="size-4 text-destructive" />
              </Button>
            </div>
          </div>

          <div class="grid grid-cols-[1fr_110px] gap-3">
            <div class="space-y-1.5">
              <Label for="ssh-host">{{ t('ssh.host') }}</Label>
              <Input
                id="ssh-host"
                v-model="host"
                :placeholder="t('ssh.hostPlaceholder')"
                :disabled="!!selectedCredential || connecting"
                class="bg-background"
              />
            </div>
            <div class="space-y-1.5">
              <Label for="ssh-port">{{ t('ssh.port') }}</Label>
              <Input
                id="ssh-port"
                v-model.number="port"
                type="number"
                min="1"
                max="65535"
                :disabled="!!selectedCredential || connecting"
                class="bg-background"
              />
            </div>
          </div>

          <div class="grid grid-cols-2 gap-3">
            <div class="space-y-1.5">
              <Label for="ssh-username">{{ t('ssh.username') }}</Label>
              <Input
                id="ssh-username"
                v-model="username"
                :placeholder="t('ssh.usernamePlaceholder')"
                :disabled="!!selectedCredential || connecting"
                class="bg-background"
              />
            </div>
            <div class="space-y-1.5">
              <Label for="ssh-password">{{ t('ssh.password') }}</Label>
              <Input
                id="ssh-password"
                v-model="password"
                type="password"
                :placeholder="selectedCredential ? t('ssh.passwordSaved') : t('ssh.passwordPlaceholder')"
                :disabled="!!selectedCredential || connecting"
                class="bg-background"
                @keyup.enter="handleConnect"
              />
            </div>
          </div>

          <div class="flex items-center gap-2">
            <Checkbox id="ssh-save" v-model="saveCredential" :disabled="!!selectedCredential || connecting" />
            <Label for="ssh-save" class="text-sm font-normal cursor-pointer">
              {{ t('ssh.saveCredential') }}
            </Label>
          </div>
        </div>

        <section class="rounded-md border p-2">
          <Button variant="ghost" size="sm" :aria-expanded="knownHostsOpen" @click="toggleKnownHosts">
            {{ t('ssh.knownHosts') }}
          </Button>
          <div v-if="knownHostsOpen" class="max-h-40 overflow-y-auto px-2">
            <Loader2 v-if="loadingKnownHosts" class="size-4 animate-spin" />
            <p v-else-if="!knownHosts.length" class="text-sm text-muted-foreground">{{ t('ssh.noKnownHosts') }}</p>
            <ul v-else class="divide-y">
              <li v-for="entry in knownHosts" :key="JSON.stringify([entry.host, entry.port])" class="flex items-center justify-between gap-2 py-2">
                <div class="min-w-0 break-all text-xs font-mono">
                  <p>{{ entry.host }}:{{ entry.port }} · {{ entry.key_type }}</p>
                  <p class="text-muted-foreground">{{ entry.fingerprint }}</p>
                </div>
                <Button variant="outline" size="sm" :disabled="deletingHost" @click="confirmHostReset(entry)">
                  {{ t('ssh.resetHostKey') }}
                </Button>
              </li>
            </ul>
          </div>
        </section>

        <DialogFooter>
          <Button variant="outline" @click="dialogVisible = false">{{ t('common.cancel') }}</Button>
          <Button :disabled="!canConnect || connecting" @click="handleConnect">
            <Loader2 v-if="connecting" class="size-4 animate-spin" />
            {{ t('ssh.connect') }}
          </Button>
        </DialogFooter>
      </template>

      <!-- ===== 终端 ===== -->
      <template v-else>
        <DialogHeader class="flex-row items-center justify-between space-y-0 px-5 py-3.5 border-b">
          <div class="flex items-center gap-2">
            <Button
              variant="ghost"
              size="icon"
              class="size-8 -my-1 shrink-0 text-muted-foreground hover:text-foreground"
              :title="t('ssh.back')"
              @click="backToForm"
            >
              <ArrowLeft class="size-4" />
            </Button>
            <DialogTitle>
              {{ t('ssh.title') }} — {{ sessionLabel }}
            </DialogTitle>
            <!-- 终端 / 文件 页签 -->
            <div class="flex items-center rounded-md border bg-muted/40 p-0.5 ml-2">
              <Button variant="plain"
                type="button"
                class="flex items-center gap-1.5 rounded px-2.5 py-1 text-xs transition-colors"
                :class="activeTab === 'terminal' ? 'bg-background text-foreground shadow-sm' : 'text-muted-foreground hover:text-foreground'"
                @click="activeTab = 'terminal'"
              >
                <TerminalSquare class="size-3.5" />
                {{ t('ssh.tabTerminal') }}
              </Button>
              <Button variant="plain"
                type="button"
                class="flex items-center gap-1.5 rounded px-2.5 py-1 text-xs transition-colors"
                :class="activeTab === 'files' ? 'bg-background text-foreground shadow-sm' : 'text-muted-foreground hover:text-foreground'"
                @click="activeTab = 'files'"
              >
                <Folder class="size-3.5" />
                {{ t('ssh.tabFiles') }}
              </Button>
            </div>
          </div>
          <DialogClose as-child>
            <Button
              variant="ghost"
              size="icon"
              class="size-8 -my-1 shrink-0 text-muted-foreground hover:text-foreground"
            >
              <X class="size-4" />
              <span class="sr-only">{{ t('common.close') }}</span>
            </Button>
          </DialogClose>
        </DialogHeader>

        <div v-show="activeTab === 'terminal'" class="relative h-[520px] bg-[#1e1e1e]">
          <div ref="terminalRef" class="size-full p-2.5 box-border terminal-wrapper" />

          <div
            v-if="connectionStatus !== 'connected'"
            class="absolute inset-0 bg-[#1e1e1e]/90 flex items-center justify-center z-10"
          >
            <div class="flex flex-col items-center gap-3 text-center text-zinc-200 px-6">
              <Loader2 v-if="connectionStatus === 'connecting'" class="size-8 animate-spin text-zinc-300" />
              <XCircle v-else-if="connectionStatus === 'disconnected'" class="size-8 text-zinc-400" />
              <AlertTriangle v-else-if="connectionStatus === 'error'" class="size-8 text-red-400" />
              <p class="text-sm text-zinc-300">{{ statusText }}</p>
              <div class="flex items-center gap-2">
                <Button
                  v-if="terminalMismatch"
                  size="sm"
                  :disabled="deletingHost"
                  @click="confirmHostReset({ host: terminalMismatch.host, port: terminalMismatch.port }, 'terminal', terminalMismatch.message)"
                >
                  {{ t('ssh.resetHostKeyAndRetry') }}
                </Button>
                <Button
                  v-else-if="connectionStatus === 'disconnected' || connectionStatus === 'error'"
                  size="sm"
                  @click="reconnect"
                >
                  {{ t('container.reconnect') }}
                </Button>
                <Button
                  v-if="connectionStatus !== 'connecting'"
                  size="sm"
                  variant="outline"
                  @click="backToForm"
                >
                  {{ t('ssh.back') }}
                </Button>
              </div>
            </div>
          </div>
        </div>

        <!-- 文件管理页签：独立 SFTP 会话，终端断开也能用 -->
        <div v-show="activeTab === 'files'" class="h-[520px] p-4 bg-background">
          <div v-if="sftpMismatch" class="flex items-center justify-between gap-2 pb-2 text-sm" role="alert">
            <span>{{ t('ssh.hostKeyChanged') }}</span>
            <Button variant="outline" size="sm" :disabled="deletingHost" @click="confirmHostReset({ host: sftpMismatch.host, port: sftpMismatch.port }, 'files', sftpMismatch.message)">
              {{ t('ssh.resetHostKeyAndRetry') }}
            </Button>
          </div>
          <SshFileExplorer
            ref="fileExplorer"
            :conn="sftpConn"
            :session-label="sessionLabel"
            :active="visible && activeTab === 'files'"
            @host-key-mismatch="sftpMismatch = $event"
          />
        </div>
      </template>
    </DialogContent>

    <AlertDialog v-model:open="resetConfirmOpen">
      <AlertDialogContent>
        <AlertDialogHeader>
          <AlertDialogTitle>{{ t('ssh.resetHostKey') }} — {{ resetTarget?.address.host }}:{{ resetTarget?.address.port }}</AlertDialogTitle>
          <AlertDialogDescription class="break-words">
            {{ t('ssh.resetHostKeyConfirm') }}
            <span v-if="resetTarget?.detail" class="mt-2 block">{{ resetTarget.detail }}</span>
          </AlertDialogDescription>
        </AlertDialogHeader>
        <AlertDialogFooter>
          <AlertDialogCancel>{{ t('common.cancel') }}</AlertDialogCancel>
          <AlertDialogAction :disabled="deletingHost" @click="resetHostKey">{{ t('common.confirm') }}</AlertDialogAction>
        </AlertDialogFooter>
      </AlertDialogContent>
    </AlertDialog>

    <!-- 删除凭证确认 -->
    <AlertDialog v-model:open="deleteConfirmOpen">
      <AlertDialogContent>
        <AlertDialogHeader>
          <AlertDialogTitle>{{ t('ssh.deleteCredential') }}</AlertDialogTitle>
          <AlertDialogDescription>
            {{ t('ssh.deleteConfirm').replace('{user}', selectedCredential?.username + '@' + selectedCredential?.host) }}
          </AlertDialogDescription>
        </AlertDialogHeader>
        <AlertDialogFooter>
          <AlertDialogCancel>{{ t('common.cancel') }}</AlertDialogCancel>
          <AlertDialogAction @click="handleDeleteCredential">
            {{ t('common.delete') }}
          </AlertDialogAction>
        </AlertDialogFooter>
      </AlertDialogContent>
    </AlertDialog>
  </Dialog>
</template>

<style scoped>
.terminal-wrapper :deep(.xterm) {
  height: 100%;
}

.terminal-wrapper :deep(.xterm-viewport) {
  overflow-y: auto !important;
}
</style>
