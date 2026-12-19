<script setup lang="ts">
import { computed } from 'vue'
import { Send } from 'lucide-vue-next'
import { useI18n } from '@/composables/useI18n'
import { Button } from '@/components/ui/button'
import { Input } from '@/components/ui/input'
import { Switch } from '@/components/ui/switch'
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from '@/components/ui/select'
import { Textarea } from '@/components/ui/textarea'
import { Label } from '@/components/ui/label'
import type { WebhookConfig } from '../api'
import { applyWebhookPreset, webhookHeaderMask, webhookPresets } from '../webhook'

const config = defineModel<WebhookConfig>({ required: true })
defineProps<{ busy: boolean }>()
defineEmits<{ test: [] }>()
const { t } = useI18n()

const headerName = computed(() => Object.keys(config.value.headers ?? {})[0] ?? '')
const headerValue = computed(() => config.value.headers?.[headerName.value] ?? '')
const presetLabels = {
  generic: 'notify.webhookGeneric',
  wecom: 'notify.webhookWeCom',
  dingtalk: 'notify.webhookDingTalk',
  feishu: 'notify.webhookFeishu',
}

function setHeader(name: string, value: string) {
  const headers = { ...config.value.headers }
  delete headers[headerName.value]
  delete headers[name]
  if (name.trim() || value) {
    headers[name] = value
  }
  config.value = { ...config.value, headers }
}

function removeHeader() {
  const headers = { ...config.value.headers }
  delete headers[headerName.value]
  config.value = { ...config.value, headers }
}
</script>

<template>
  <section class="space-y-3 rounded-lg border p-4">
    <div class="flex flex-wrap items-center justify-between gap-2">
      <div class="flex items-center gap-2.5">
        <Switch id="notify-webhook-enabled" v-model="config.enabled" />
        <Label for="notify-webhook-enabled">{{ t('notify.webhookEnabled') }}</Label>
      </div>
      <Button type="button" variant="outline" size="sm" :disabled="busy" @click="$emit('test')">
        <Send />{{ t('notify.webhookTest') }}
      </Button>
    </div>
    <div class="grid gap-3 sm:grid-cols-[1fr_auto]">
      <div class="space-y-1.5">
        <Label for="notify-webhook-url">{{ t('notify.webhookUrl') }}</Label>
        <Input id="notify-webhook-url" v-model="config.url" type="url" placeholder="https://" />
      </div>
      <div class="space-y-1.5">
        <Label for="notify-webhook-method">{{ t('notify.webhookMethod') }}</Label>
        <Select v-model="config.method">
          <SelectTrigger id="notify-webhook-method" class="w-full"><SelectValue /></SelectTrigger>
          <SelectContent>
            <SelectItem value="POST">POST</SelectItem>
            <SelectItem value="PUT">PUT</SelectItem>
          </SelectContent>
        </Select>
      </div>
    </div>
    <div class="space-y-1.5">
      <Label for="notify-webhook-content-type">Content-Type</Label>
      <Input id="notify-webhook-content-type" v-model="config.content_type" />
    </div>
    <div class="flex items-center gap-2.5">
      <Switch id="notify-webhook-private" v-model="config.allow_private" aria-describedby="notify-webhook-private-hint" />
      <Label for="notify-webhook-private">{{ t('notify.webhookPrivate') }}</Label>
    </div>
    <p id="notify-webhook-private-hint" class="text-xs text-muted-foreground">{{ t('notify.webhookPrivateHint') }}</p>
    <div class="grid gap-3 sm:grid-cols-2">
      <div class="space-y-1.5">
        <Label for="notify-webhook-header">{{ t('notify.webhookHeader') }}</Label>
        <Input id="notify-webhook-header" :model-value="headerName" placeholder="Authorization"
          @update:model-value="value => setHeader(String(value), headerValue === webhookHeaderMask ? '' : headerValue)" />
      </div>
      <div class="space-y-1.5">
        <Label for="notify-webhook-secret">{{ t('notify.webhookSecret') }}</Label>
        <Input id="notify-webhook-secret" type="password" autocomplete="new-password"
          :model-value="headerValue === webhookHeaderMask ? '' : headerValue"
          :placeholder="headerValue === webhookHeaderMask ? '**** · ' + t('notify.webhookKeepSecret') : ''"
          @update:model-value="value => setHeader(headerName || 'Authorization', String(value) || (headerValue === webhookHeaderMask ? webhookHeaderMask : ''))" />
      </div>
    </div>
    <Button v-if="Object.keys(config.headers ?? {}).length" type="button" variant="outline" size="sm" @click="removeHeader">
      {{ t('notify.webhookRemoveHeader') }}
    </Button>
    <div class="space-y-2">
      <Label for="notify-webhook-template">{{ t('notify.webhookTemplate') }}</Label>
      <div class="flex flex-wrap gap-1.5">
        <Button v-for="(_, preset) in webhookPresets" :key="preset" type="button" variant="outline" size="sm"
          @click="config = applyWebhookPreset(config, preset)">
          {{ t(presetLabels[preset]) }}
        </Button>
      </div>
      <Textarea id="notify-webhook-template" v-model="config.payload_template" rows="6" class="w-full font-mono text-sm" />
      <p class="text-xs text-muted-foreground">{{ t('notify.webhookTemplateHint') }}</p>
      <code class="block text-xs break-all" v-pre>{{title}} {{content}} {{level}} {{event}} {{node}} {{container}} {{time}}</code>
    </div>
  </section>
</template>
