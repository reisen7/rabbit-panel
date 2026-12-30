<script setup lang="ts">
import { onBeforeUnmount } from 'vue'
import { cancelAllConfirms, useConfirm } from '@/composables/useConfirm'
import { useI18n } from '@/composables/useI18n'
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

const { t } = useI18n()
const { pending, handleResult } = useConfirm()
onBeforeUnmount(cancelAllConfirms)
</script>

<template>
  <AlertDialog
    v-for="request in pending ? [pending] : []"
    :key="request.id"
    :open="true"
    @update:open="open => !open && handleResult(false, request)"
  >
    <AlertDialogContent @escape-key-down="handleResult(false, request)">
      <AlertDialogHeader>
        <AlertDialogTitle>{{ request.title || t('common.confirm') }}</AlertDialogTitle>
        <AlertDialogDescription v-if="request.description">
          {{ request.description }}
        </AlertDialogDescription>
      </AlertDialogHeader>
      <AlertDialogFooter>
        <AlertDialogCancel @click="handleResult(false, request)">
          {{ request.cancelText || t('common.cancel') }}
        </AlertDialogCancel>
        <AlertDialogAction
          :variant="request.destructive ? 'destructive' : 'default'"
          @click.capture="handleResult(true, request)"
        >
          {{ request.confirmText || t('common.confirm') }}
        </AlertDialogAction>
      </AlertDialogFooter>
    </AlertDialogContent>
  </AlertDialog>
</template>
