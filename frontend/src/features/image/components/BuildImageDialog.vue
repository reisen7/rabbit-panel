<script setup lang="ts">
import { ref, reactive, computed, watch, nextTick, onUnmounted } from 'vue'
import { Loader2 } from 'lucide-vue-next'
import { useI18n } from '@/composables/useI18n'
import { useToast } from '@/composables/useToast'
import { imageApi, type BuildMessage } from '../api'
import { Badge } from '@/components/ui/badge'
import { Button } from '@/components/ui/button'
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from '@/components/ui/dialog'
import { Input } from '@/components/ui/input'
import { Label } from '@/components/ui/label'
import { Textarea } from '@/components/ui/textarea'

const props = defineProps<{
  visible: boolean
}>()

const emit = defineEmits<{
  (e: 'update:visible', value: boolean): void
  (e: 'built'): void
}>()

const { t } = useI18n()
const toast = useToast()

const dialogVisible = computed({
  get: () => props.visible,
  set: (value) => {
    if (!value && building.value) return
    emit('update:visible', value)
  },
})

const form = reactive({
  name: '',
  tag: 'latest',
  dockerfile: '',
})

const errors = reactive({
  name: '',
  tag: '',
  dockerfile: '',
})

const building = ref(false)
const buildResult = ref<'success' | 'failed' | 'unknown'>()
const buildLogs = ref<BuildMessage[]>([])
const logsContainer = ref<HTMLElement>()

const dockerfilePlaceholder = `FROM node:18-alpine
WORKDIR /app
COPY package*.json ./
RUN npm install
COPY . .
EXPOSE 3000
CMD ["npm", "start"]`

watch(
  buildLogs,
  () => {
    nextTick(() => {
      if (logsContainer.value) {
        logsContainer.value.scrollTop = logsContainer.value.scrollHeight
      }
    })
  },
  { deep: true }
)

function handleClose() {
  if (building.value) return
  resetForm()
  emit('update:visible', false)
}

function resetForm() {
  form.name = ''
  form.tag = 'latest'
  form.dockerfile = ''
  errors.name = ''
  errors.tag = ''
  errors.dockerfile = ''
  buildLogs.value = []
  buildResult.value = undefined
}

function validate(): boolean {
  errors.name = form.name.trim() ? '' : t('image.nameRequired')
  errors.tag = form.tag.trim() ? '' : t('image.tagRequired')
  errors.dockerfile = form.dockerfile.trim() ? '' : t('image.dockerfileRequired')
  return !errors.name && !errors.tag && !errors.dockerfile
}

let buildController: AbortController | null = null

onUnmounted(() => {
  buildController?.abort()
  buildController = null
})

async function handleBuild() {
  if (building.value || !validate()) return
  const controller = new AbortController()
  buildController = controller
  building.value = true
  buildResult.value = undefined
  buildLogs.value = []

  try {
    const result = await imageApi.build(
      { imageName: form.name.trim(), tag: form.tag.trim(), dockerfile: form.dockerfile },
      entry => buildLogs.value.push(entry),
      controller.signal
    )
    if (controller.signal.aborted || result === 'unauthorized') return
    buildResult.value = result
    if (result === 'unknown') {
      toast.warning(t('image.buildUnknown'))
      return
    }
    toast.success(t('image.buildSuccess'))
    emit('built')
  } catch (error) {
    if (controller.signal.aborted) return
    const message = error instanceof Error && error.message ? error.message : t('image.buildFailed')
    buildLogs.value.push({ type: 'error', message })
    buildResult.value = 'failed'
    toast.error(t('image.buildFailed'))
  } finally {
    controller.abort()
    if (buildController === controller) {
      buildController = null
    }
    building.value = false
  }
}
</script>

<template>
  <Dialog v-model:open="dialogVisible">
    <DialogContent
      class="sm:max-w-[700px] max-h-[90vh] flex flex-col"
      :show-close-button="!building"
      @interact-outside.prevent
      @escape-key-down="(e) => { if (building) e.preventDefault() }"
    >
      <DialogHeader>
        <DialogTitle>{{ t('image.build') }}</DialogTitle>
        <DialogDescription class="sr-only">{{ t('image.dockerfilePlaceholder') }}</DialogDescription>
      </DialogHeader>

      <div class="flex-1 overflow-y-auto space-y-4 pr-1 py-1">
        <div class="grid grid-cols-1 sm:grid-cols-3 gap-4">
          <div class="sm:col-span-2 space-y-1.5">
            <Label for="build-img-name">
              {{ t('image.imageName') }} <span class="text-destructive">*</span>
            </Label>
            <Input
              id="build-img-name"
              v-model="form.name"
              :placeholder="t('image.nameRequired')"
              :disabled="building"
              @input="errors.name = ''"
            />
            <p v-if="errors.name" class="text-xs text-destructive">{{ errors.name }}</p>
          </div>

          <div class="space-y-1.5">
            <Label for="build-img-tag">
              {{ t('image.imageTag') }} <span class="text-destructive">*</span>
            </Label>
            <Input
              id="build-img-tag"
              v-model="form.tag"
              placeholder="latest"
              :disabled="building"
              @input="errors.tag = ''"
            />
            <p v-if="errors.tag" class="text-xs text-destructive">{{ errors.tag }}</p>
          </div>
        </div>

        <div class="space-y-1.5">
          <Label for="build-dockerfile">
            {{ t('image.dockerfile') }} <span class="text-destructive">*</span>
          </Label>
          <Textarea
            id="build-dockerfile"
            v-model="form.dockerfile"
            rows="11"
            :placeholder="dockerfilePlaceholder"
            :disabled="building"
            class="font-mono text-xs leading-relaxed min-h-[220px]"
            @input="errors.dockerfile = ''"
          />
          <p v-if="errors.dockerfile" class="text-xs text-destructive">{{ errors.dockerfile }}</p>
        </div>

        <div v-if="buildLogs.length > 0 || buildResult" class="rounded-lg border overflow-hidden">
          <div class="flex items-center justify-between px-3.5 py-2 bg-muted/50 border-b text-xs font-medium">
            <span>{{ t('image.buildLogs') }}</span>
            <Badge v-if="building" variant="warning">{{ t('image.building') }}</Badge>
            <Badge v-else-if="buildResult === 'success'" variant="success">{{ t('image.buildSuccess') }}</Badge>
            <Badge v-else-if="buildResult === 'unknown'" variant="warning" class="whitespace-normal">
              {{ t('image.buildUnknown') }}
            </Badge>
            <Badge v-else-if="buildResult === 'failed'" variant="destructive">{{ t('image.buildFailed') }}</Badge>
          </div>
          <div
            v-if="buildLogs.length"
            ref="logsContainer"
            class="max-h-[240px] overflow-y-auto p-3 bg-zinc-950 text-zinc-100 font-mono text-xs leading-relaxed space-y-0.5"
          >
            <div
              v-for="(log, index) in buildLogs"
              :key="index"
              class="whitespace-pre-wrap break-all"
              :class="{
                'text-red-400': log.type === 'error',
                'text-amber-400': log.type === 'warning',
                'text-emerald-400': log.type === 'success',
              }"
            >
              {{ log.message }}
            </div>
          </div>
        </div>
      </div>

      <DialogFooter class="gap-2 pt-2">
        <Button type="button" variant="outline" :disabled="building" @click="handleClose">
          {{ t('common.cancel') }}
        </Button>
        <Button :disabled="building" @click="handleBuild">
          <Loader2 v-if="building" class="animate-spin" />
          {{ building ? t('image.building') : t('image.build') }}
        </Button>
      </DialogFooter>
    </DialogContent>
  </Dialog>
</template>
