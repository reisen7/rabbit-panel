<script setup lang="ts">
import type { PrimitiveProps } from 'reka-ui'
import type { HTMLAttributes } from 'vue'
import type { ButtonVariants } from '.'
import { Primitive } from 'reka-ui'
import { cn } from '@/lib/utils'
import { buttonVariants } from '.'

interface Props extends PrimitiveProps {
  variant?: ButtonVariants['variant'] | 'plain'
  size?: ButtonVariants['size']
  class?: HTMLAttributes['class']
}

const props = withDefaults(defineProps<Props>(), {
  as: 'button',
})
</script>

<template>
  <Primitive
    data-slot="button"
    :as="as"
    :as-child="asChild"
    :class="cn(
      variant === 'plain'
        ? 'focus-visible:outline-2 focus-visible:outline-ring disabled:pointer-events-none disabled:opacity-50'
        : buttonVariants({ variant, size }),
      props.class,
    )"
  >
    <slot />
  </Primitive>
</template>
