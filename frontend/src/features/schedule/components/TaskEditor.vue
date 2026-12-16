<script setup lang="ts">
import { computed, onMounted, reactive, ref, watch } from 'vue'
import { Clock3, X } from 'lucide-vue-next'
import { Input } from '@/components/ui/input'
import { useI18n } from '@/composables/useI18n'
import { Badge } from '@/components/ui/badge'
import { Button } from '@/components/ui/button'
import { EditableSelect, Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from '@/components/ui/select'
import { Switch } from '@/components/ui/switch'
import { Dialog, DialogContent, DialogDescription, DialogHeader, DialogTitle, DialogFooter } from '@/components/ui/dialog'
import { containerApi } from '@/features/container/api'
import type { ContainerInfo } from '@/features/container/types'
import { schedules } from '../api'
import { buildChecks, type CheckBatch } from '../batch'
import { expression, formatTime, frequencies, parsePattern } from '../timing'
import { operations, type Action, type Task, type TaskInput } from '../types'

const props = defineProps<{ task?: Task; inspection?: boolean; saving: boolean; batch?: CheckBatch }>()
const emit = defineEmits<{ close: []; save: [input: TaskInput]; createChecks: [inputs: TaskInput[]] }>()
const { t, language } = useI18n()
const name = ref(props.task?.name ?? '')
const inspection = props.task ? props.task.action === 'check' : !!props.inspection
const action = ref<Action | undefined>(props.task?.action ?? (inspection ? 'check' : undefined))
const title = inspection
  ? (props.task ? 'schedule.editCheck' : 'schedule.createCheck')
  : (props.task ? 'schedule.edit' : 'schedule.create')
const enabled = ref(props.task?.enabled ?? true)
const multiple = inspection && !props.task
const target = ref<string | string[]>(multiple ? [] : props.task?.containerId.slice(0, 12) ?? '')
const targets = ref<ContainerInfo[]>([])
const loading = ref(true)
const pattern = reactive(parsePattern(props.task?.cron))
const cron = computed(() => expression(pattern))
const hourlyMinute = computed({
  get: () => Number(pattern.time.split(':')[1] || 0),
  set: (minute: number) => { pattern.time = '00:' + String(minute).padStart(2, '0') },
})
watch(() => pattern.frequency, (frequency, previous) => {
  if (frequency === 'custom') pattern.custom = expression({ ...pattern, frequency: previous })
  if (frequency === 'hourly' && !pattern.time) pattern.time = '00:00'
})
const timezone = ref(props.task?.timezone ?? (Intl.DateTimeFormat().resolvedOptions().timeZone || 'UTC'))
const zones = [...new Set([timezone.value, 'Asia/Shanghai', 'UTC', 'Asia/Tokyo', 'Asia/Singapore', 'Europe/London', 'America/New_York'])]
const nextAt = ref(0)
const invalid = ref(false)
const available = computed(() => {
  if (!multiple || !props.batch) return targets.value
  const created = new Set(props.batch.createdIds)
  return targets.value.filter(item => !created.has(item.id))
})
const targetOptions = computed(() => available.value.map(({ id, name }) => ({ value: id, label: name, detail: id })))
const selected = computed(() => {
  const ids = new Set(Array.isArray(target.value) ? target.value : [target.value])
  return available.value.filter(item => ids.has(item.id))
})
const missingTarget = computed(() => props.task && target.value && !loading.value && !selected.value.length
  ? props.task.containerName + ' · ' + t('schedule.missing')
  : undefined)
const canSave = computed(() => !props.saving && !!action.value && !!name.value.trim() && selected.value.length > 0 && nextAt.value > 0)
const isBatch = computed(() => multiple && (selected.value.length > 1 || !!props.batch))

function selectMatches(matches: { value: string }[]) {
  if (!Array.isArray(target.value)) return
  target.value = [...new Set([...target.value, ...matches.map(item => item.value)])]
}

function removeTarget(id: string) {
  if (Array.isArray(target.value)) target.value = target.value.filter(value => value !== id)
}

watch(() => props.batch?.createdIds.length, () => {
  if (multiple) target.value = selected.value.map(item => item.id)
})

onMounted(async () => {
  try {
    targets.value = await containerApi.list()
  } catch {
    targets.value = []
  } finally {
    loading.value = false
  }
})

// Always preview using the node's clock and the same parser that dispatches the job.
watch([cron, timezone], ([rule, zone], _, onCleanup) => {
  let current = true
  nextAt.value = 0
  invalid.value = false
  const timer = setTimeout(async () => {
    try {
      const time = await schedules.preview({ cron: rule, timezone: zone.trim() })
      if (current) nextAt.value = time
    } catch {
      if (current) invalid.value = true
    }
  }, 300)
  onCleanup(() => { current = false; clearTimeout(timer) })
}, { immediate: true })

function submit() {
  if (!canSave.value || !action.value) return
  const settings = { name: name.value.trim(), enabled: enabled.value, cron: cron.value, timezone: timezone.value.trim() }
  if (isBatch.value) {
    emit('createChecks', buildChecks(settings, selected.value))
    return
  }
  const id = selected.value[0]!.id
  emit('save', {
    ...settings, action: action.value, revision: props.task?.revision ?? 0,
    containerId: props.task?.containerId.startsWith(id) ? props.task.containerId : id,
  })
}
</script>

<template>
  <Dialog open @update:open="open => !open && !saving && emit('close')">
    <DialogContent :show-close-button="!saving" class="sm:max-w-lg max-h-[90dvh] overflow-y-auto">
      <DialogHeader>
        <DialogTitle>{{ t(title) }}</DialogTitle>
        <DialogDescription>{{ t('schedule.binding') }}</DialogDescription>
      </DialogHeader>
      <form class="grid min-w-0 gap-4 text-sm" :aria-busy="saving" :inert="saving" @submit.prevent="submit">
        <label>{{ t('schedule.name') }}
          <Input v-model="name" class="bg-background text-sm font-normal" maxlength="80" required :placeholder="t(inspection ? 'schedule.example' : 'schedule.actionExample')" />
        </label>
        <div class="grid grid-cols-1 gap-3" :class="{ 'sm:grid-cols-2': !inspection }">
          <div class="field">
            <label v-if="!multiple" for="task-target">{{ t('schedule.target') }}</label>
            <EditableSelect id="task-target" v-model="target" :label="t('schedule.target')"
              :options="targetOptions" selection-only required :disabled="loading || saving || !available.length"
              :missing-label="missingTarget" :placeholder="t(loading ? 'common.loading' : 'schedule.select')"
              :empty-text="t('schedule.noTargetMatch')">
              <template #selection="{ matches, filtering }">
                <div class="flex items-center justify-between gap-1">
                  <label for="task-target">{{ t('schedule.multiTarget') }}</label>
                  <Button type="button" variant="plain" class="text-xs text-primary hover:underline"
                    :disabled="saving || !matches.length" @mousedown.prevent @click="selectMatches(matches)">
                    {{ t(filtering ? 'schedule.selectMatches' : 'schedule.selectAll') }}
                  </Button>
                </div>
              </template>
            </EditableSelect>
          </div>
          <div v-if="!inspection" class="field">
            <label for="task-action">{{ t('schedule.action') }}</label>
            <Select v-model="action" :disabled="saving">
              <SelectTrigger id="task-action" class="w-full bg-background"><SelectValue :placeholder="t('schedule.selectAction')" /></SelectTrigger>
              <SelectContent>
                <SelectItem v-for="value in operations" :key="value" :value="value">{{ t('schedule.' + value) }}</SelectItem>
              </SelectContent>
            </Select>
          </div>
        </div>
        <div v-if="multiple && selected.length" class="-mt-1 space-y-2">
          <div class="flex items-center justify-between gap-2 text-xs">
            <span aria-live="polite" class="text-muted-foreground">{{ t('schedule.selectedCount', { count: selected.length }) }}</span>
            <Button type="button" variant="plain" class="shrink-0 hover:underline" :disabled="saving" @click="target = []">
              {{ t('schedule.clear') }}
            </Button>
          </div>
          <div class="flex max-h-24 flex-wrap gap-1.5 overflow-y-auto">
            <Badge v-for="item in selected" :key="item.id" variant="secondary" class="max-w-full gap-1.5 py-1">
              <span class="truncate" :title="item.name + ' · ' + item.id">{{ item.name }}</span>
              <Button type="button" variant="plain" :disabled="saving" class="shrink-0 hover:text-destructive"
                :aria-label="t('schedule.deselect', { name: item.name })" @click="removeTarget(item.id)"><X class="size-3" /></Button>
            </Badge>
          </div>
        </div>
        <p v-if="multiple && batch && !saving && batch.failed" role="alert" class="text-xs text-destructive">
          {{ t('schedule.batchFailed', { saved: batch.total - batch.failed, failed: batch.failed }) }}
        </p>
        <p v-if="!loading && !targets.length" class="text-destructive text-xs">{{ t('schedule.noContainers') }}</p>
        <p v-else-if="action === 'check'" class="text-muted-foreground text-xs -mt-2">{{ t('schedule.checkHint') }}</p>
        <div class="grid grid-cols-2 gap-3">
          <div class="field">
            <label for="task-frequency">{{ t('schedule.repeat') }}</label>
            <Select v-model="pattern.frequency">
              <SelectTrigger id="task-frequency" class="w-full bg-background"><SelectValue /></SelectTrigger>
              <SelectContent>
                <SelectItem v-for="value in frequencies" :key="value" :value="value">{{ t('schedule.' + value) }}</SelectItem>
              </SelectContent>
            </Select>
          </div>
          <div v-if="pattern.frequency === 'interval'" class="field">
            <label for="task-interval">{{ t('schedule.minutes') }}</label>
            <Select v-model="pattern.minutes">
              <SelectTrigger id="task-interval" class="w-full bg-background"><SelectValue /></SelectTrigger>
              <SelectContent>
                <SelectItem v-for="n in [5, 10, 15, 20, 30]" :key="n" :value="n">{{ n }}</SelectItem>
              </SelectContent>
            </Select>
          </div>
          <div v-else-if="pattern.frequency === 'hourly'" class="field">
            <label for="task-minute">{{ t('schedule.minute') }}</label>
            <Select v-model="hourlyMinute">
              <SelectTrigger id="task-minute" class="w-full bg-background"><SelectValue /></SelectTrigger>
              <SelectContent class="max-h-[min(16rem,var(--reka-select-content-available-height))]">
                <SelectItem v-for="n in 60" :key="n" :value="n - 1">{{ n - 1 }}</SelectItem>
              </SelectContent>
            </Select>
          </div>
          <label v-else-if="pattern.frequency !== 'custom'">{{ t('common.time') }}
            <Input v-model="pattern.time" class="bg-background text-sm font-normal" type="time" required />
          </label>
          <div v-if="pattern.frequency === 'weekly'" class="field col-span-2">
            <label for="task-weekday">{{ t('schedule.weekday') }}</label>
            <Select v-model="pattern.day">
              <SelectTrigger id="task-weekday" class="w-full bg-background"><SelectValue /></SelectTrigger>
              <SelectContent>
                <SelectItem v-for="d in [1, 2, 3, 4, 5, 6, 0]" :key="d" :value="d">{{ t('schedule.day' + d) }}</SelectItem>
              </SelectContent>
            </Select>
          </div>
          <label v-if="pattern.frequency === 'custom'" class="col-span-2">{{ t('schedule.cronHint') }}
            <Input v-model="pattern.custom" maxlength="120" placeholder="0 3 * * 1-5" required class="bg-background font-mono text-sm font-normal" />
          </label>
        </div>
        <div class="field">
          <label for="task-timezone">{{ t('schedule.zone') }}</label>
          <EditableSelect id="task-timezone" v-model="timezone" :label="t('schedule.zone')" :options="zones"
            required :maxlength="80" placeholder="Asia/Shanghai" />
        </div>
        <div class="rounded-lg bg-muted/60 p-3 space-y-2">
          <div class="flex items-center justify-between gap-2">
            <span>{{ t('schedule.enabled') }}</span>
            <Switch v-model="enabled" :aria-label="t('schedule.enabled')" />
          </div>
          <div class="flex items-start gap-2 text-xs text-muted-foreground" aria-live="polite">
            <Clock3 class="size-4 shrink-0" />
            <span v-if="invalid" class="text-destructive">{{ t('schedule.invalid') }}</span>
            <span v-else-if="!nextAt">{{ t('common.loading') }}</span>
            <span v-else>{{ t(enabled ? 'schedule.next' : 'schedule.paused') }}
              <b v-if="enabled">{{ formatTime(nextAt, timezone.trim(), language) }}</b> · <code>{{ cron }}</code>
            </span>
          </div>
        </div>
        <DialogFooter>
          <Button type="button" variant="outline" :disabled="saving" @click="emit('close')">{{ t('common.cancel') }}</Button>
          <Button type="submit" :disabled="!canSave">
            <template v-if="multiple && saving && batch">{{ t('schedule.batchProgress', { done: batch.finished, total: batch.total }) }}</template>
            <template v-else-if="isBatch">{{ t('schedule.createBatch', { count: selected.length }) }}</template>
            <template v-else>{{ t('common.save') }}</template>
          </Button>
        </DialogFooter>
      </form>
    </DialogContent>
  </Dialog>
</template>

<style scoped>
@reference "../../../styles/index.css";
label, .field { @apply grid gap-1.5 min-w-0 font-medium; }
</style>
