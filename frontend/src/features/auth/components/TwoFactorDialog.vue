<script setup lang="ts">
import { computed, onBeforeUnmount, ref, watch } from 'vue'
import { isAxiosError } from 'axios'
import { Copy, Download, Loader2, RefreshCw, ShieldCheck, ShieldOff } from 'lucide-vue-next'
import { Badge } from '@/components/ui/badge'
import { Button } from '@/components/ui/button'
import { Dialog, DialogContent, DialogDescription, DialogHeader, DialogTitle } from '@/components/ui/dialog'
import { Input } from '@/components/ui/input'
import { Label } from '@/components/ui/label'
import { useI18n } from '@/composables/useI18n'
import { useToast } from '@/composables/useToast'
import { copyText } from '@/utils/clipboard'
import { getErrorMessage } from '@/utils/request'
import { authApi } from '../api'
import type { TotpRecoveryCodesResponse, TotpSetupResponse, TotpStatusResponse } from '../types'

const props = defineProps<{ modelValue: boolean }>()
const emit = defineEmits<{ 'update:modelValue': [value: boolean] }>()
const { t } = useI18n()
const toast = useToast()

type Action = 'enable' | 'regenerate' | 'disable'
const status = ref<TotpStatusResponse | null>(null)
const action = ref<Action | null>(null)
const busy = ref(false)
const setupData = ref<TotpSetupResponse | null>(null)
const password = ref('')
const code = ref('')
const recoveryCodes = ref<string[]>([])
let sequence = 0

const canSubmit = computed(() => {
  if (busy.value || !password.value || !action.value) return false
  return /^\d{6}$/.test(code.value) ||
    (action.value === 'disable' && /^[a-z0-9]{4}-?[a-z0-9]{4}$/i.test(code.value.trim()))
})

function selectAction(next: Action | null) {
  password.value = ''
  code.value = ''
  setupData.value = null
  recoveryCodes.value = []
  action.value = next
}

function reset() {
  sequence++
  busy.value = false
  status.value = null
  selectAction(null)
}

function close() {
  reset()
  emit('update:modelValue', false)
}

// A closed dialog must never receive secrets or codes from an earlier opening.
async function runRequest<T>(send: () => Promise<T>, accept: (result: T) => void) {
  if (!props.modelValue || busy.value) return
  const current = ++sequence
  busy.value = true
  try {
    const result = await send()
    if (current === sequence) accept(result)
  } catch (error) {
    if (current !== sequence || !status.value) return
    const response = isAxiosError(error) ? error.response : undefined
    if (response?.status !== 401) toast.error(getErrorMessage(response?.data) || t('auth.totp.failed'))
  } finally {
    if (current === sequence) busy.value = false
  }
}

function loadStatus() {
  return runRequest(authApi.getTotpStatus, result => { status.value = result })
}

function startSetup() {
  return runRequest(authApi.setupTotp, result => {
    selectAction('enable')
    setupData.value = result
  })
}

function showCodes(result: TotpRecoveryCodesResponse) {
  selectAction(null)
  status.value = { enabled: true, recovery_codes_remaining: result.recovery_codes_remaining }
  recoveryCodes.value = result.recovery_codes
}

function submit() {
  if (!canSubmit.value) return
  const credentials = { password: password.value, code: code.value.trim() }
  if (action.value === 'enable' && setupData.value) {
    const setup_token = setupData.value.setup_token
    return runRequest(() => authApi.enableTotp({ ...credentials, setup_token }), showCodes)
  }
  if (action.value === 'regenerate') {
    return runRequest(() => authApi.regenerateRecoveryCodes(credentials), showCodes)
  }
  if (action.value === 'disable') {
    return runRequest(() => authApi.disableTotp(credentials), () => {
      selectAction(null)
      status.value = { enabled: false, recovery_codes_remaining: 0 }
      toast.success(t('auth.totp.disabled'))
    })
  }
}

async function copy(value: string) {
  if (await copyText(value)) toast.success(t('auth.totp.copied'))
  else toast.error(t('auth.totp.copyFailed'))
}

function downloadCodes() {
  const file = new Blob([recoveryCodes.value.join('\n') + '\n'], { type: 'text/plain;charset=utf-8' })
  const link = document.createElement('a')
  link.href = URL.createObjectURL(file)
  link.download = 'rabbit-panel-recovery-codes.txt'
  link.click()
  setTimeout(() => URL.revokeObjectURL(link.href), 0)
}

watch(() => props.modelValue, open => {
  reset()
  if (open) void loadStatus()
}, { immediate: true, flush: 'sync' })
onBeforeUnmount(reset)
</script>

<template>
  <Dialog :open="modelValue" @update:open="open => { if (!open) close() }">
    <DialogContent
      class="max-h-[90dvh] overflow-y-auto sm:max-w-[460px]"
      @interact-outside="event => { if (recoveryCodes.length || (action && busy)) event.preventDefault() }"
    >
      <DialogHeader>
        <DialogTitle class="flex items-center gap-2">
          <ShieldCheck class="size-5 text-primary" />
          {{ recoveryCodes.length ? t('auth.totp.codes') : t('auth.totp.title') }}
        </DialogTitle>
        <DialogDescription v-if="recoveryCodes.length" class="rounded-md bg-amber-500/10 p-3 text-amber-800 dark:text-amber-300">
          {{ t('auth.totp.oneTime') }}
        </DialogDescription>
        <DialogDescription v-else-if="setupData">{{ t('auth.totp.scan') }}</DialogDescription>
        <DialogDescription v-else-if="status?.enabled" class="flex flex-wrap items-center gap-2">
          <Badge variant="success">{{ t('auth.totp.active') }}</Badge>
          {{ t('auth.totp.remaining', { count: status.recovery_codes_remaining }) }}
        </DialogDescription>
        <DialogDescription v-else>{{ t('auth.totp.description') }}</DialogDescription>
      </DialogHeader>

      <template v-if="!status">
        <div v-if="busy" role="status" class="flex items-center justify-center gap-2 py-4 text-sm text-muted-foreground">
          <Loader2 class="size-4 animate-spin" /> {{ t('common.loading') }}
        </div>
        <template v-else>
          <p role="alert" class="text-sm text-destructive">{{ t('auth.totp.loadFailed') }}</p>
          <Button variant="outline" @click="loadStatus">{{ t('auth.totp.retry') }}</Button>
        </template>
      </template>

      <template v-else-if="recoveryCodes.length">
        <div class="grid grid-cols-2 gap-2 rounded-lg border bg-muted/50 p-4 text-center font-mono text-sm tracking-wider">
          <code v-for="item in recoveryCodes" :key="item">{{ item }}</code>
        </div>
        <div class="flex flex-wrap gap-2">
          <Button variant="outline" class="flex-1" @click="copy(recoveryCodes.join('\n'))">
            <Copy /> {{ t('auth.totp.copyAll') }}
          </Button>
          <Button variant="outline" class="flex-1" @click="downloadCodes">
            <Download /> {{ t('auth.totp.download') }}
          </Button>
        </div>
        <Button @click="close">{{ t('auth.totp.done') }}</Button>
      </template>

      <form v-else-if="action" class="min-w-0 space-y-4" @submit.prevent="submit">
        <div v-if="setupData" class="space-y-2">
          <img
            v-if="setupData.qr_code?.startsWith('data:image/png;base64,')"
            :src="setupData.qr_code" :alt="t('auth.totp.qrAlt')"
            class="mx-auto size-44 rounded-lg bg-white p-1"
          />
          <p class="text-sm font-medium">{{ t('auth.totp.secret') }}</p>
          <div class="flex items-center gap-2 rounded-md border bg-muted/50 px-3 py-2">
            <code class="flex-1 select-all break-all text-sm">{{ setupData.secret }}</code>
            <Button type="button" size="icon-sm" variant="ghost" :aria-label="t('auth.totp.copySecret')" @click="copy(setupData.secret)">
              <Copy />
            </Button>
          </div>
        </div>
        <p v-else class="text-sm" :class="action === 'disable' ? 'text-destructive' : 'text-muted-foreground'">
          {{ action === 'disable' ? t('auth.totp.disableWarning') : t('auth.totp.replaceWarning') }}
        </p>
        <div class="space-y-2">
          <Label for="totp-password">{{ t('auth.totp.password') }}</Label>
          <Input id="totp-password" v-model="password" :disabled="busy" type="password" autocomplete="current-password" />
        </div>
        <div class="space-y-2">
          <Label for="totp-code">{{ action === 'disable' ? t('auth.totp.codeOrRecovery') : t('auth.totp.authenticatorCode') }}</Label>
          <Input
            id="totp-code" v-model="code" class="font-mono" :disabled="busy" autocomplete="one-time-code"
            :inputmode="action === 'disable' ? 'text' : 'numeric'" :maxlength="action === 'disable' ? 9 : 6"
            spellcheck="false"
          />
        </div>
        <div class="flex flex-wrap-reverse justify-end gap-2">
          <Button type="button" variant="outline" :disabled="busy" @click="selectAction(null)">{{ t('common.cancel') }}</Button>
          <Button type="submit" :variant="action === 'disable' ? 'destructive' : 'default'" :disabled="!canSubmit">
            <Loader2 v-if="busy" class="animate-spin" />
            {{ t('auth.totp.' + action) }}
          </Button>
        </div>
      </form>

      <template v-else-if="status.enabled">
        <Button variant="outline" @click="selectAction('regenerate')">
          <RefreshCw /> {{ t('auth.totp.regenerate') }}
        </Button>
        <Button variant="destructive" @click="selectAction('disable')">
          <ShieldOff /> {{ t('auth.totp.disable') }}
        </Button>
      </template>

      <Button v-else :disabled="busy" @click="startSetup">
        <Loader2 v-if="busy" class="animate-spin" /> {{ t('auth.totp.start') }}
      </Button>
    </DialogContent>
  </Dialog>
</template>
