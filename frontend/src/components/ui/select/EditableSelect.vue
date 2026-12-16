<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { Check, ChevronDown } from 'lucide-vue-next'
import {
  ComboboxAnchor, ComboboxContent, ComboboxEmpty, ComboboxInput, ComboboxItem,
  ComboboxItemIndicator, ComboboxPortal, ComboboxRoot, ComboboxTrigger,
} from 'reka-ui'
import { cn } from '@/lib/utils'
import { inputClasses } from '@/components/ui/input/styles'

interface Option {
  value: string
  label: string
  detail?: string
}

const props = defineProps<{
  id: string
  label: string
  options: readonly (string | Option)[]
  selectionOnly?: boolean
  emptyText?: string
  missingLabel?: string
  placeholder?: string
  maxlength?: number
  disabled?: boolean
  required?: boolean
}>()

const value = defineModel<string | string[]>({ required: true })
const multiple = computed(() => Array.isArray(value.value))
const query = ref('')
// Leave the committed selections visible without an old search when re-enabled.
watch(() => props.disabled, disabled => {
  if (disabled && multiple.value) query.value = ''
})

const choices = computed<Option[]>(() => props.options.map(option =>
  typeof option === 'string' ? { value: option, label: option } : option,
))
const selected = computed(() => choices.value.find(option => option.value === value.value))

function displayText(option: Option) {
  return option.detail ? option.label + ' · ' + option.detail : option.label
}

const inputText = computed({
  get() {
    if (Array.isArray(value.value)) return query.value
    if (!props.selectionOnly) return value.value
    if (!value.value) return query.value
    return selected.value ? displayText(selected.value) : props.missingLabel ?? ''
  },
  set(text: string) {
    if (multiple.value) {
      query.value = text
      return
    }
    if (!props.selectionOnly) {
      value.value = text
      return
    }
    // A search is not a selection. Never submit a stale ID while replacing it.
    query.value = text
    value.value = ''
  },
})

// Reka resets its filter on close. Keep an unfinished search filtered on reopen.
const visibleChoices = computed(() => {
  if (!multiple.value && (!props.selectionOnly || value.value)) return choices.value
  const term = query.value.trim().toLowerCase()
  return term ? choices.value.filter(option => displayText(option).toLowerCase().includes(term)) : choices.value
})

function selectCurrentText(event: Event) {
  if (!multiple.value && props.selectionOnly && value.value && event.target instanceof HTMLInputElement) {
    event.target.select()
  }
}
</script>

<template>
  <slot v-if="multiple" name="selection" :matches="visibleChoices" :filtering="!!query.trim()" />
  <ComboboxRoot v-model="value" :multiple="multiple" :disabled="disabled" open-on-click
    :ignore-filter="selectionOnly || multiple"
    :reset-search-term-on-blur="false" :reset-search-term-on-select="false">
    <ComboboxAnchor class="relative">
      <ComboboxInput :id="id" v-model="inputText" data-slot="input"
        :placeholder="placeholder" :maxlength="maxlength" :required="required && !multiple" :disabled="disabled"
        :class="cn(inputClasses, 'bg-background pr-10 text-sm font-normal', missingLabel && 'text-destructive')"
        @keydown.enter="multiple && !$event.isComposing && $event.preventDefault()"
        :title="selectionOnly ? inputText : undefined" @focus="selectCurrentText" @click="selectCurrentText" />
      <ComboboxTrigger type="button" :aria-label="label" :disabled="disabled"
        class="absolute inset-y-0 right-0 rounded-md px-3 text-muted-foreground disabled:opacity-50">
        <ChevronDown class="size-4 opacity-50" />
      </ComboboxTrigger>
    </ComboboxAnchor>
    <ComboboxPortal>
      <ComboboxContent position="popper" :side-offset="4"
        class="z-50 w-[var(--reka-combobox-trigger-width)] max-h-[min(18rem,var(--reka-combobox-content-available-height))] overflow-y-auto rounded-md border bg-popover p-1 text-sm text-popover-foreground shadow-md empty:hidden!">
        <ComboboxEmpty v-if="emptyText" class="px-2 py-2 text-muted-foreground">{{ emptyText }}</ComboboxEmpty>
        <ComboboxItem v-for="option in visibleChoices" :key="option.value" :value="option.value"
          :text-value="displayText(option)" :title="option.label"
          class="relative flex shrink-0 cursor-pointer items-center gap-2 rounded-sm py-1.5 pl-2 pr-8 outline-none data-[state=checked]:font-medium select-none data-highlighted:bg-accent data-highlighted:text-accent-foreground">
          <span class="truncate">{{ option.label }}</span>
          <span v-if="option.detail" class="shrink-0 font-mono text-xs text-muted-foreground">{{ option.detail }}</span>
          <ComboboxItemIndicator class="absolute right-2"><Check class="size-4 text-muted-foreground" /></ComboboxItemIndicator>
        </ComboboxItem>
      </ComboboxContent>
    </ComboboxPortal>
  </ComboboxRoot>
</template>
