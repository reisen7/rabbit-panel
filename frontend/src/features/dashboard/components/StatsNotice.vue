<script setup lang="ts">
import { AlertTriangle } from 'lucide-vue-next'
import { Badge } from '@/components/ui/badge'
import { useI18n } from '@/composables/useI18n'
import { useSystemStore } from '../store'

const { t } = useI18n()
const system = useSystemStore()
</script>

<template>
  <Badge v-if="system.error" role="status" variant="warning" class="whitespace-normal">
    <AlertTriangle aria-hidden="true" />
    {{ system.hasStats ? t('system.statsStale', { time: system.stats.time }) : t('system.statsUnavailable') }}
  </Badge>
</template>
