<script setup lang="ts">
import { computed, nextTick, ref, watch } from 'vue'
import { Search } from 'lucide-vue-next'
import { Button } from '@/components/ui/button'
import { Dialog, DialogContent, DialogDescription, DialogTitle } from '@/components/ui/dialog'
import { Input } from '@/components/ui/input'
import { useI18n } from '@/composables/useI18n'
import { filterCommands, type CommandGroup, type CommandItem } from './commandPalette'

const props = defineProps<{
  open: boolean
  items: CommandItem[]
}>()

const emit = defineEmits<{
  (e: 'update:open', value: boolean): void
}>()

const GROUP_ORDER: CommandGroup[] = ['pages', 'containers', 'compose', 'nodes', 'actions']

const { t } = useI18n()
const query = ref('')
const activeIndex = ref(0)
const inputField = ref<InstanceType<typeof Input> | null>(null)
const inputRef = computed(() => inputField.value?.$el as HTMLInputElement | undefined)
const itemElements = new Map<string, HTMLElement>()

const filteredItems = computed(() => filterCommands(props.items, query.value))
const enabledItems = computed(() => filteredItems.value.filter((item) => !item.disabled))
const groupedSections = computed(() =>
  GROUP_ORDER.map((group) => ({
    group,
    label: t(`commandPalette.groups.${group}`),
    items: filteredItems.value.filter((item) => item.group === group),
  })).filter((section) => section.items.length > 0),
)

const safeActiveIndex = computed(() => {
  const count = enabledItems.value.length
  if (count === 0) return -1
  return Math.min(Math.max(activeIndex.value, 0), count - 1)
})

const activeItemId = computed(() => enabledItems.value[safeActiveIndex.value]?.id ?? null)

watch(
  () => props.open,
  (open) => {
    if (!open) return
    query.value = ''
    activeIndex.value = 0
    void nextTick(() => inputRef.value?.focus())
  },
  { immediate: true },
)

watch(query, () => {
  activeIndex.value = 0
})

function handleOpenChange(value: boolean) {
  emit('update:open', value)
}

function setItemElement(id: string, element: unknown) {
  const dom = element instanceof HTMLElement
    ? element
    : (element as { $el?: unknown } | null)?.$el
  if (dom instanceof HTMLElement) {
    itemElements.set(id, dom)
  } else {
    itemElements.delete(id)
  }
}

function scrollActiveIntoView() {
  const id = activeItemId.value
  if (!id) return
  itemElements.get(id)?.scrollIntoView?.({ block: 'nearest' })
}

function moveActive(delta: 1 | -1) {
  const count = enabledItems.value.length
  if (count === 0) return
  const current = safeActiveIndex.value
  activeIndex.value = delta > 0 ? (current + 1) % count : (current - 1 + count) % count
  void nextTick(scrollActiveIntoView)
}

function setActiveItem(item: CommandItem) {
  if (item.disabled) return
  const index = enabledItems.value.findIndex((entry) => entry.id === item.id)
  if (index >= 0) activeIndex.value = index
}

function runItem(item: CommandItem) {
  if (item.disabled) return
  emit('update:open', false)
  item.run()
}

function handleKeydown(event: KeyboardEvent) {
  if (event.isComposing) return
  if (event.key === 'ArrowDown') {
    event.preventDefault()
    moveActive(1)
    return
  }
  if (event.key === 'ArrowUp') {
    event.preventDefault()
    moveActive(-1)
    return
  }
  if (event.key === 'Enter') {
    const item = enabledItems.value[safeActiveIndex.value]
    if (!item) return
    event.preventDefault()
    runItem(item)
    return
  }
  if (event.key === 'Escape') {
    event.preventDefault()
    event.stopPropagation()
    emit('update:open', false)
  }
}
</script>

<template>
  <Dialog :open="open" @update:open="handleOpenChange">
    <DialogContent
      :show-close-button="false"
      class="top-[15%] translate-y-0 gap-0 overflow-hidden p-0 sm:max-w-lg"
      @keydown="handleKeydown"
    >
      <DialogTitle class="sr-only">{{ t('commandPalette.title') }}</DialogTitle>
      <DialogDescription class="sr-only">{{ t('commandPalette.placeholder') }}</DialogDescription>

      <div data-slot="command-palette" class="flex max-h-[70vh] flex-col">
        <div class="flex items-center gap-2 border-b px-3">
          <Search class="size-4 shrink-0 text-muted-foreground" />
          <Input
            ref="inputField"
            v-model="query"
            type="text"
            role="combobox"
            aria-autocomplete="list"
            aria-controls="command-palette-list"
            :aria-expanded="true"
            :placeholder="t('commandPalette.placeholder')"
            data-slot="command-palette-input"
            class="h-11 w-full border-0 bg-transparent px-0 text-sm shadow-none outline-none focus-visible:ring-0 dark:bg-transparent placeholder:text-muted-foreground"
          />
        </div>

        <div
          v-if="filteredItems.length === 0"
          data-slot="command-palette-empty"
          class="px-4 py-10 text-center text-sm text-muted-foreground"
        >
          {{ t('commandPalette.empty') }}
        </div>

        <div
          v-else
          id="command-palette-list"
          role="listbox"
          class="max-h-[50vh] overflow-y-auto p-2"
        >
          <div
            v-for="section in groupedSections"
            :key="section.group"
            :data-group="section.group"
            class="mb-2 last:mb-0"
          >
            <div class="px-2 py-1.5 text-[11px] font-medium uppercase tracking-wide text-muted-foreground">
              {{ section.label }}
            </div>
            <Button
              v-for="item in section.items"
              :key="item.id"
              :ref="(el) => setItemElement(item.id, el)"
              variant="plain"
              type="button"
              role="option"
              :disabled="item.disabled"
              :aria-selected="item.id === activeItemId"
              :data-command-id="item.id"
              :data-active="item.id === activeItemId ? 'true' : undefined"
              class="flex w-full cursor-pointer items-center justify-between gap-3 rounded-md px-2.5 py-2 text-left text-sm transition-colors disabled:pointer-events-none disabled:opacity-45"
              :class="item.id === activeItemId ? 'bg-accent text-accent-foreground' : 'hover:bg-accent/60'"
              @click="runItem(item)"
              @mousemove="setActiveItem(item)"
            >
              <span class="min-w-0 flex-1">
                <span class="block truncate font-medium">{{ item.title }}</span>
                <span v-if="item.subtitle" class="block truncate text-xs text-muted-foreground">
                  {{ item.subtitle }}
                </span>
              </span>
              <span
                v-if="item.badge"
                class="shrink-0 rounded-full border px-1.5 py-0.5 font-mono text-[10px] text-muted-foreground"
              >
                {{ item.badge }}
              </span>
            </Button>
          </div>
        </div>

        <div class="flex items-center justify-between gap-2 border-t px-3 py-2 text-[11px] text-muted-foreground">
          <span class="flex items-center gap-1.5">
            <kbd class="rounded border bg-muted px-1 font-mono">↑↓</kbd>
            {{ t('commandPalette.hints.navigate') }}
          </span>
          <span class="flex items-center gap-1.5">
            <kbd class="rounded border bg-muted px-1 font-mono">↵</kbd>
            {{ t('commandPalette.hints.select') }}
          </span>
          <span class="flex items-center gap-1.5">
            <kbd class="rounded border bg-muted px-1 font-mono">Esc</kbd>
            {{ t('commandPalette.hints.close') }}
          </span>
        </div>
      </div>
    </DialogContent>
  </Dialog>
</template>
