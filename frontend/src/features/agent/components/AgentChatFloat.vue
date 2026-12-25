<script setup lang="ts">
import { computed, ref, nextTick, onMounted, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import {
  Bot,
  Loader2,
  Maximize2,
  MessageSquare,
  Minimize2,
  Send,
  Sparkles,
  Trash2,
  User,
  X,
} from 'lucide-vue-next'
import { useRouter } from 'vue-router'
import { useAgentChat } from '../useAgentChat'
import { useAgentStore } from '../store'
import { renderDiagnosisMarkdown } from '../diagnosis'
import { useFloatWindowsStore } from '@/layouts/floatWindows'
import { Avatar, AvatarFallback } from '@/components/ui/avatar'
import { Badge } from '@/components/ui/badge'
import { Button } from '@/components/ui/button'
import { Input } from '@/components/ui/input'
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from '@/components/ui/dialog'
import AgentConfirmCard from './AgentConfirmCard.vue'

const { t } = useI18n()
const router = useRouter()
const floatWindows = useFloatWindowsStore()
const agentStore = useAgentStore()

const isOpen = ref(false)
const isExpanded = ref(false)
const inputMessage = ref('')
const messagesRef = ref<HTMLElement>()
const inputWrapperRef = ref<HTMLElement>()

const focusInput = () => {
  nextTick(() => {
    const el = inputWrapperRef.value?.querySelector('input')
    el?.focus()
  })
}

watch(isOpen, (val) => {
  if (val) {
    floatWindows.active = 'agent'
    refreshAgentStatus()
    loadHistory()
    focusInput()
    scrollToBottom()
  }
})

// 另一个悬浮窗（镜像搜索）展开时收起本窗口
watch(
  () => floatWindows.active,
  (val) => {
    if (val && val !== 'agent' && isOpen.value) isOpen.value = false
  }
)

const toggleExpand = () => {
  isExpanded.value = !isExpanded.value
}

const setInput = (text: string) => {
  inputMessage.value = text
  focusInput()
}



const scrollToBottom = () => {
  nextTick(() => {
    if (messagesRef.value) {
      messagesRef.value.scrollTop = messagesRef.value.scrollHeight
    }
  })
}

const {
  messages,
  isThinking,
  waitingReply,
  confirmations,
  agentStatus,
  renderMarkdown,
  refreshAgentStatus,
  loadHistory,
  clearHistory,
  resolveConfirm,
  sendMessage: sendChatMessage,
} = useAgentChat(scrollToBottom)

const goAgentSettings = () => {
  isOpen.value = false
  if (agentStore.diagnosisOpen) agentStore.closeDiagnosis()
  router.push({ name: 'agentSettings' })
}

const clearMessages = clearHistory

const sendMessage = async () => {
  const userMsg = inputMessage.value.trim()
  if (!userMsg) return
  await sendChatMessage(userMsg, () => {
    inputMessage.value = ''
    focusInput()
  })
  focusInput()
}

const diagnosisOpen = computed({
  get: () => agentStore.diagnosisOpen,
  set: (open: boolean) => {
    if (!open) agentStore.closeDiagnosis()
  },
})

const cancelDiagnosis = () => agentStore.cancelDiagnosis()
const closeDiagnosis = () => agentStore.closeDiagnosis()

onMounted(() => {
  refreshAgentStatus()
  loadHistory()
})
</script>

<template>
  <div class="fixed right-5 bottom-5 z-40">
    <!-- Floating Button -->
    <transition name="bounce">
      <Button
        v-show="!isOpen"
        size="icon"
        class="size-13 rounded-full shadow-lg hover:scale-105 transition-transform"
        :aria-label="t('agent.chatTitle')"
        @click="isOpen = true"
      >
        <MessageSquare class="size-5" />
      </Button>
    </transition>

    <!-- Chat Window -->
    <transition name="chat-popup">
      <div
        v-show="isOpen"
        class="absolute right-0 bottom-0 flex flex-col rounded-xl border bg-card text-card-foreground shadow-2xl overflow-hidden origin-bottom-right transition-all duration-200"
        :class="isExpanded ? 'w-[min(52vw,760px)] h-[72vh]' : 'w-[380px] max-w-[calc(100vw-2.5rem)] h-[520px]'"
      >
        <div class="flex items-center justify-between px-4 py-3 border-b bg-muted/40">
          <div class="flex items-center gap-2 font-semibold text-sm">
            <Bot class="size-4 text-primary" />
            <span>{{ t('agent.chatTitle') }}</span>
            <Badge v-if="agentStatus === 'ready'" variant="success">{{ t('agent.connected') }}</Badge>
            <Badge v-else-if="agentStatus === 'disabled'" variant="secondary">{{ t('agent.disabled') }}</Badge>
            <Badge v-else-if="agentStatus === 'error'" variant="destructive">{{ t('agent.disconnected') }}</Badge>
            <Badge v-else variant="warning">{{ t('agent.unconfigured') }}</Badge>
          </div>
          <div class="flex items-center gap-1">
            <Button
              variant="ghost"
              size="icon-sm"
              :title="isExpanded ? '缩小' : '放大'"
              @click="toggleExpand"
            >
              <Minimize2 v-if="isExpanded" class="size-4" />
              <Maximize2 v-else class="size-4" />
            </Button>
            <Button variant="ghost" size="icon-sm" :disabled="agentStore.isBusy" @click="clearMessages">
              <Trash2 class="size-4" />
            </Button>
            <Button variant="ghost" size="icon-sm" @click="isOpen = false">
              <X class="size-4" />
            </Button>
          </div>
        </div>

        <div
          v-if="agentStatus !== 'ready'"
          class="flex items-center justify-between gap-2 px-3.5 py-2 border-b bg-amber-500/10 text-xs text-amber-600 dark:text-amber-400"
        >
          <span>{{ agentStatus === 'disabled' ? t('agent.disabledHint') : agentStatus === 'error' ? t('agent.connectionError') : t('agent.incompleteHint') }}</span>
          <Button variant="outline" size="sm" class="h-6 px-2 text-xs shrink-0" @click="goAgentSettings">
            {{ t('agent.goSettings') }}
          </Button>
        </div>

        <div ref="messagesRef" class="flex-1 overflow-y-auto p-3.5 bg-muted/20 space-y-3">
          <div
            v-if="messages.length === 0"
            class="h-full flex flex-col items-center justify-center text-center gap-4 px-4"
          >
            <div class="size-11 rounded-full bg-muted flex items-center justify-center text-muted-foreground">
              <Bot class="size-5" />
            </div>
            <p class="text-sm text-muted-foreground">{{ t('agent.welcome') }}</p>
            <div class="flex flex-wrap gap-2 justify-center">
              <Button variant="outline" size="sm" @click="setInput(t('agent.checkStatus'))">
                {{ t('agent.checkStatus') }}
              </Button>
              <Button variant="outline" size="sm" @click="setInput(t('agent.listContainers'))">
                {{ t('agent.listContainers') }}
              </Button>
            </div>
          </div>

          <div
            v-for="(msg, index) in messages"
            :key="index"
            class="flex gap-2.5 items-start"
            :class="msg.role === 'user' ? 'flex-row-reverse' : ''"
          >
            <Avatar class="size-7 shrink-0">
              <AvatarFallback
                :class="msg.role === 'user' ? 'bg-primary text-primary-foreground' : 'bg-secondary text-secondary-foreground'"
              >
                <User v-if="msg.role === 'user'" class="size-3.5" />
                <Bot v-else class="size-3.5" />
              </AvatarFallback>
            </Avatar>
            <div
              class="max-w-[78%] rounded-xl px-3 py-2 text-[13px] leading-relaxed"
              :class="msg.role === 'user'
                ? 'bg-primary text-primary-foreground rounded-br-xs'
                : 'bg-card text-card-foreground border rounded-bl-xs shadow-xs'"
            >
              <div v-if="msg.role === 'user'" class="whitespace-pre-wrap">{{ msg.content }}</div>
              <div v-else class="content-markdown" v-html="renderMarkdown(msg.content)" />
            </div>
          </div>

          <div v-for="item in confirmations" :key="item.id" class="flex gap-2.5 items-start">
            <Avatar class="size-7 shrink-0">
              <AvatarFallback class="bg-amber-100 text-amber-700 dark:bg-amber-950 dark:text-amber-400">
                <Bot class="size-3.5" />
              </AvatarFallback>
            </Avatar>
            <div class="max-w-[85%] flex-1">
              <AgentConfirmCard :item="item" compact @resolve="resolveConfirm" />
            </div>
          </div>

          <div v-if="waitingReply" class="flex gap-2.5 items-start">
            <Avatar class="size-7 shrink-0 animate-pulse">
              <AvatarFallback class="bg-secondary text-secondary-foreground">
                <Loader2 class="size-3.5 animate-spin" />
              </AvatarFallback>
            </Avatar>
            <div class="rounded-xl rounded-bl-xs border bg-card px-3 py-2.5 shadow-xs flex items-center gap-1.5">
              <span class="size-1.5 rounded-full bg-muted-foreground/70 animate-bounce [animation-delay:0ms]" />
              <span class="size-1.5 rounded-full bg-muted-foreground/70 animate-bounce [animation-delay:150ms]" />
              <span class="size-1.5 rounded-full bg-muted-foreground/70 animate-bounce [animation-delay:300ms]" />
            </div>
          </div>
        </div>

        <div ref="inputWrapperRef" class="flex items-center gap-2 p-3 border-t bg-card">
          <Input
            v-model="inputMessage"
            :placeholder="t('agent.inputPlaceholder')"
            :disabled="isThinking || agentStore.isBusy"
            class="h-8 text-sm"
            @keydown.enter.prevent="sendMessage"
          />
          <Button size="icon-sm" :disabled="isThinking || agentStore.isBusy" @click="sendMessage">
            <Send class="size-3.5" />
          </Button>
        </div>
      </div>
    </transition>

    <Dialog v-model:open="diagnosisOpen">
      <DialogContent
        overlay-class="z-[55]"
        class="z-[55] sm:max-w-[720px] max-h-[85vh] flex flex-col gap-0 p-0 overflow-hidden"
        data-testid="diagnosis-dialog"
      >
        <DialogHeader class="px-5 pt-4 pb-3 border-b space-y-2">
          <div class="flex items-center gap-2 pr-8">
            <Sparkles class="size-4 text-primary shrink-0" />
            <DialogTitle class="text-base">{{ agentStore.diagnosisTitle || t('agent.diagnosisTitle') }}</DialogTitle>
            <Badge variant="secondary" class="text-[11px] shrink-0">{{ t('agent.diagnosisReadOnly') }}</Badge>
          </div>
          <DialogDescription
            v-if="agentStore.diagnosisTargetLabel"
            class="font-mono text-xs break-all"
          >
            {{ t('agent.diagnosisTarget', { target: agentStore.diagnosisTargetLabel }) }}
          </DialogDescription>
        </DialogHeader>

        <div class="flex-1 min-h-0 overflow-y-auto p-5 space-y-4">
          <div
            v-if="agentStore.diagnosisNeedsSettings"
            class="flex flex-wrap items-center justify-between gap-3 rounded-lg border border-amber-500/30 bg-amber-500/10 px-3 py-2 text-xs text-amber-700 dark:text-amber-400"
          >
            <span>{{ agentStore.diagnosisError || t('agent.incompleteHint') }}</span>
            <Button variant="outline" size="sm" class="h-7 px-2.5 text-xs shrink-0" @click="goAgentSettings">
              {{ t('agent.goSettings') }}
            </Button>
          </div>
          <div v-else-if="agentStore.diagnosisNotices.length" class="space-y-1.5">
            <div
              v-for="notice in agentStore.diagnosisNotices"
              :key="notice"
              class="rounded-md border border-amber-500/30 bg-amber-500/10 px-3 py-1.5 text-xs text-amber-700 dark:text-amber-400"
            >
              {{ notice }}
            </div>
          </div>

          <div
            v-if="agentStore.diagnosisSummary"
            class="rounded-lg border bg-muted/30 px-3 py-2 text-xs"
          >
            <p class="whitespace-pre-wrap break-words">{{ agentStore.diagnosisSummary }}</p>
          </div>

          <div
            v-if="agentStore.diagnosisStatus === 'preparing' || agentStore.diagnosisStatus === 'streaming'"
            class="flex items-center gap-2 text-sm text-muted-foreground"
          >
            <Loader2 class="size-4 animate-spin" />
            <span>
              {{ agentStore.diagnosisStatus === 'preparing' ? t('agent.diagnosisPreparing') : t('agent.thinking') }}
            </span>
          </div>

          <div
            v-if="agentStore.diagnosisReply"
            class="content-markdown text-sm leading-relaxed"
            v-html="renderDiagnosisMarkdown(agentStore.diagnosisReply)"
          />

          <p
            v-if="agentStore.diagnosisStatus === 'error' && !agentStore.diagnosisNeedsSettings && agentStore.diagnosisError"
            class="text-sm text-destructive break-words"
          >
            {{ agentStore.diagnosisError }}
          </p>
          <p
            v-else-if="agentStore.diagnosisStatus === 'cancelled'"
            class="text-sm text-muted-foreground"
          >
            {{ t('agent.diagnosisCancelled') }}
          </p>
        </div>

        <DialogFooter class="px-5 py-3 border-t sm:justify-end gap-2">
          <Button
            v-if="agentStore.diagnosisStatus === 'preparing' || agentStore.diagnosisStatus === 'streaming'"
            variant="outline"
            @click="cancelDiagnosis"
          >
            {{ t('common.cancel') }}
          </Button>
          <Button @click="closeDiagnosis">{{ t('common.close') }}</Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  </div>
</template>

<style scoped>
.content-markdown :deep(p) {
  margin: 0 0 8px 0;
}
.content-markdown :deep(p:last-child) {
  margin-bottom: 0;
}
.content-markdown :deep(hr) {
  border: none;
  border-top: 1px dashed var(--border);
  margin: 12px 0;
}
.content-markdown :deep(ul),
.content-markdown :deep(ol) {
  margin: 8px 0;
  padding-left: 20px;
}
.content-markdown :deep(li) {
  margin-bottom: 4px;
}
.content-markdown :deep(pre) {
  background: var(--muted);
  padding: 10px 12px;
  border-radius: 8px;
  overflow-x: auto;
  font-size: 12px;
  margin: 8px 0;
  border: 1px solid var(--border);
}
.content-markdown :deep(code) {
  font-family: ui-monospace, SFMono-Regular, Menlo, Monaco, Consolas, monospace;
  background: var(--muted);
  padding: 1px 4px;
  border-radius: 4px;
  font-size: 12px;
}
.content-markdown :deep(pre code) {
  padding: 0;
  background: transparent;
}
.content-markdown :deep(table) {
  width: 100%;
  border-collapse: collapse;
  margin: 8px 0;
  font-size: 12px;
}
.content-markdown :deep(th),
.content-markdown :deep(td) {
  border: 1px solid var(--border);
  padding: 6px 10px;
  text-align: left;
}
.content-markdown :deep(th) {
  background: var(--muted);
  font-weight: 600;
}
.content-markdown :deep(blockquote) {
  margin: 8px 0;
  padding: 8px 12px;
  border-left: 3px solid var(--primary);
  background: var(--muted);
  border-radius: 6px;
  font-size: 12px;
  word-break: break-all;
}
.content-markdown :deep(blockquote p) {
  margin: 0;
}

.bounce-enter-active {
  transition: all 0.25s cubic-bezier(0.34, 1.56, 0.64, 1);
}
.bounce-leave-active {
  transition: all 0.15s ease-in;
}
.bounce-enter-from,
.bounce-leave-to {
  transform: scale(0);
  opacity: 0;
}

.chat-popup-enter-active,
.chat-popup-leave-active {
  transition: all 0.2s ease;
}
.chat-popup-enter-from,
.chat-popup-leave-to {
  opacity: 0;
  transform: scale(0.92) translateY(12px);
}
</style>
