<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { AlertTriangle, Loader2 } from 'lucide-vue-next'
import { useI18n } from '@/composables/useI18n'
import { makeImageRecreationChecks, makeRecreationCheck, recreationCheckLimits, type ConfigPlan } from '../config'
import type { RecreationCheckInput } from '../types'
import { Button } from '@/components/ui/button'
import { Input } from '@/components/ui/input'
import { Dialog, DialogContent, DialogDescription, DialogHeader, DialogTitle } from '@/components/ui/dialog'

const props = defineProps<{
  plan: ConfigPlan
  running: boolean
  saving: boolean
  hasHealthcheck: boolean | null
}>()
const visible = defineModel<boolean>('visible', { required: true })
const emit = defineEmits<{ confirm: [check?: RecreationCheckInput] }>()
const { t } = useI18n()

const healthLimits = recreationCheckLimits.health_timeout_seconds
const stabilityLimits = recreationCheckLimits.stability_seconds

const capabilityKnown = computed(() => typeof props.hasHealthcheck === 'boolean')
const imageChanged = computed(() => props.plan.rows.some(row => row.key === 'image'))
const needsCheck = computed(() => props.plan.recreate && props.running && capabilityKnown.value)
const showImageChecks = computed(() => needsCheck.value && imageChanged.value)
const showSingleCheck = computed(() => needsCheck.value && !imageChanged.value)
const singleLimits = computed(() => props.hasHealthcheck === true ? healthLimits : stabilityLimits)

const healthSeconds = ref<string | number>(healthLimits.recommended)
const stabilitySeconds = ref<string | number>(stabilityLimits.recommended)
const singleSeconds = computed({
  get: () => props.hasHealthcheck === true ? healthSeconds.value : stabilitySeconds.value,
  set: (value: string | number) => {
    if (props.hasHealthcheck === true) healthSeconds.value = value
    else stabilitySeconds.value = value
  },
})

const healthCheck = computed(() => makeRecreationCheck(true, healthSeconds.value))
const stabilityCheck = computed(() => makeRecreationCheck(false, stabilitySeconds.value))
const singleCheck = computed(() => makeRecreationCheck(props.hasHealthcheck === true, singleSeconds.value))
const combinedCheck = computed(() => makeImageRecreationChecks(healthSeconds.value, stabilitySeconds.value))
const check = computed<RecreationCheckInput | undefined>(() => {
  if (!needsCheck.value) return undefined
  const result = imageChanged.value ? combinedCheck.value : singleCheck.value
  return result ?? undefined
})
const canConfirm = computed(() => {
  if (props.saving || props.plan.blocked) return false
  if (!needsCheck.value) return true
  return imageChanged.value ? combinedCheck.value !== null : singleCheck.value !== null
})

watch([visible, () => props.hasHealthcheck, imageChanged], ([open]) => {
  if (!open) return
  healthSeconds.value = healthLimits.recommended
  stabilitySeconds.value = stabilityLimits.recommended
})

function confirm() {
  if (!canConfirm.value) return
  emit('confirm', check.value)
}
</script>

<template>
  <Dialog :open="visible" @update:open="value => { if (!saving) visible = value }">
    <DialogContent class="flex max-h-[88dvh] flex-col sm:max-w-xl" :show-close-button="!saving">
      <DialogHeader>
        <DialogTitle>{{ t('config.review') }}</DialogTitle>
        <DialogDescription>{{ t(plan.recreate ? 'config.rebuild' : 'config.live') }}</DialogDescription>
      </DialogHeader>
      <div class="min-h-0 overflow-y-auto text-sm">
        <div v-if="plan.recreate" class="mb-3 flex gap-2 rounded-md border border-amber-500/30 bg-amber-500/10 p-3 text-amber-800 dark:text-amber-300">
          <AlertTriangle class="mt-0.5 size-4 shrink-0" />
          <div>{{ t(running ? 'config.downtime' : 'config.keepStopped') }} {{ t('config.loss') }}</div>
        </div>
        <p v-if="plan.recreate && !capabilityKnown" class="mb-3 rounded-md border px-3 py-2 text-xs text-muted-foreground">
          {{ t('config.oldWorkerChecks') }}
        </p>
        <p v-if="plan.recreate && capabilityKnown && imageChanged" class="mb-3 text-xs text-muted-foreground">
          {{ t('config.imageHealthTip') }}
        </p>
        <fieldset v-if="showSingleCheck" :disabled="saving" class="mb-3 space-y-2 rounded-md border p-3">
          <legend class="px-1 font-medium">{{ t(hasHealthcheck ? 'config.healthTimeout' : 'config.stabilityPeriod') }}</legend>
          <p class="text-xs text-muted-foreground">{{ t(hasHealthcheck ? 'config.healthTimeoutTip' : 'config.stabilityPeriodTip') }}</p>
          <div class="flex flex-wrap items-center gap-2">
            <Input v-model="singleSeconds" :aria-label="t(hasHealthcheck ? 'config.healthTimeout' : 'config.stabilityPeriod')"
              :aria-invalid="!singleCheck" class="w-24" type="number" min="1" :max="singleLimits.max" step="1" />
            <Button v-for="preset in singleLimits.presets" :key="preset" type="button" size="sm"
              :variant="Number(singleSeconds) === preset ? 'secondary' : 'outline'" @click="singleSeconds = preset">
              {{ t('config.seconds', { seconds: preset }) }}
            </Button>
          </div>
          <p class="text-xs" :class="singleCheck ? 'text-muted-foreground' : 'text-destructive'">
            {{ t('config.secondsRange', { max: singleLimits.max, recommended: singleLimits.recommended }) }}
          </p>
        </fieldset>
        <fieldset v-if="showImageChecks" :disabled="saving" class="mb-3 space-y-4 rounded-md border p-3">
          <div class="space-y-2">
            <p class="font-medium">{{ t('config.healthTimeout') }}</p>
            <p class="text-xs text-muted-foreground">{{ t('config.healthTimeoutTip') }}</p>
            <div class="flex flex-wrap items-center gap-2">
              <Input v-model="healthSeconds" :aria-label="t('config.healthTimeout')"
                :aria-invalid="!healthCheck" class="w-24" type="number" min="1" :max="healthLimits.max" step="1" />
              <Button v-for="preset in healthLimits.presets" :key="preset" type="button" size="sm"
                :variant="Number(healthSeconds) === preset ? 'secondary' : 'outline'" @click="healthSeconds = preset">
                {{ t('config.seconds', { seconds: preset }) }}
              </Button>
            </div>
            <p class="text-xs" :class="healthCheck ? 'text-muted-foreground' : 'text-destructive'">
              {{ t('config.secondsRange', { max: healthLimits.max, recommended: healthLimits.recommended }) }}
            </p>
          </div>
          <div class="space-y-2 border-t pt-3">
            <p class="font-medium">{{ t('config.stabilityPeriodNoHealth') }}</p>
            <p class="text-xs text-muted-foreground">{{ t('config.stabilityPeriodTip') }}</p>
            <div class="flex flex-wrap items-center gap-2">
              <Input v-model="stabilitySeconds" :aria-label="t('config.stabilityPeriodNoHealth')"
                :aria-invalid="!stabilityCheck" class="w-24" type="number" min="1" :max="stabilityLimits.max" step="1" />
              <Button v-for="preset in stabilityLimits.presets" :key="preset" type="button" size="sm"
                :variant="Number(stabilitySeconds) === preset ? 'secondary' : 'outline'" @click="stabilitySeconds = preset">
                {{ t('config.seconds', { seconds: preset }) }}
              </Button>
            </div>
            <p class="text-xs" :class="stabilityCheck ? 'text-muted-foreground' : 'text-destructive'">
              {{ t('config.secondsRange', { max: stabilityLimits.max, recommended: stabilityLimits.recommended }) }}
            </p>
          </div>
        </fieldset>
        <div class="grid grid-cols-2 gap-3 px-2 text-xs text-muted-foreground">
          <span>{{ t('config.before') }}</span><span>{{ t('config.after') }}</span>
        </div>
        <div v-for="row in plan.rows" :key="row.key" class="border-b p-2">
          <p class="mb-1 font-medium">{{ t(row.label) }}<span v-if="row.key === 'env'" class="ml-2 text-xs text-muted-foreground">{{ t('config.envChanges') }}</span></p>
          <div class="grid grid-cols-2 gap-3 whitespace-pre-wrap font-mono text-xs [overflow-wrap:anywhere]">
            <span class="text-muted-foreground">{{ row.before || '—' }}</span>
            <span>{{ row.after || '—' }}</span>
          </div>
        </div>
      </div>
      <div class="flex justify-end gap-2">
        <Button variant="outline" :disabled="saving" @click="visible = false">{{ t('common.cancel') }}</Button>
        <Button :variant="plan.recreate ? 'destructive' : 'default'" :disabled="!canConfirm" @click="confirm">
          <Loader2 v-if="saving" class="animate-spin" />
          {{ t(saving ? 'config.saving' : plan.recreate ? 'config.confirm' : 'common.save') }}
        </Button>
      </div>
    </DialogContent>
  </Dialog>
</template>
