<script setup lang="ts">
import { computed, onUnmounted, ref, watch } from 'vue'
import { RouterLink } from 'vue-router'
import { CheckCircle2, ExternalLink, Loader2, ShieldAlert, ShieldCheck } from 'lucide-vue-next'
import { useI18n } from '@/composables/useI18n'
import { getTargetNodeId } from '@/features/node/targetNode'
import { containerLocation } from '@/features/container/location'
import { formatBytes } from '@/utils/format'
import { insightsApi, type HealthAuditFinding, type HealthAuditResponse } from '../api'
import { Badge } from '@/components/ui/badge'
import { Button } from '@/components/ui/button'
import { Card, CardContent, CardDescription, CardHeader, CardTitle } from '@/components/ui/card'

const { t } = useI18n()

const running = ref(false)
const failed = ref(false)
const report = ref<HealthAuditResponse | null>(null)

let controller: AbortController | null = null
let runSeq = 0

const scoreVariant = computed<'success' | 'warning' | 'destructive'>(() => {
  const score = report.value?.score ?? 100
  if (score >= 85) return 'success'
  if (score >= 60) return 'warning'
  return 'destructive'
})

function severityVariant(severity: HealthAuditFinding['severity']): 'destructive' | 'warning' | 'secondary' {
  if (severity === 'high') return 'destructive'
  if (severity === 'medium') return 'warning'
  return 'secondary'
}

function severityLabel(severity: HealthAuditFinding['severity']): string {
  return t(`insights.severity.${severity}`)
}

function findingTitle(finding: HealthAuditFinding): string {
  switch (finding.rule) {
    case 'public_db_port':
      return t('insights.rules.publicDbPort', { name: finding.target_name })
    case 'privileged_container':
      return t('insights.rules.privileged', { name: finding.target_name })
    case 'no_memory_limit':
      return t('insights.rules.noMemoryLimit', { name: finding.target_name })
    case 'abnormal_container':
      return t('insights.rules.abnormal', { name: finding.target_name })
    case 'unused_images': {
      const size = Number(finding.meta || 0)
      return t('insights.rules.unusedImages', { count: finding.detail, size: formatBytes(size) })
    }
    case 'unused_volumes':
      return t('insights.rules.unusedVolumes', { count: finding.detail })
    case 'stopped_containers':
      return t('insights.rules.stoppedContainers', { count: finding.detail })
    default:
      return `${finding.rule}: ${finding.target_name}`
  }
}

function findingLink(finding: HealthAuditFinding) {
  if (finding.resource_type === 'image') return { path: '/images' }
  if (finding.resource_type === 'volume') return { path: '/volumes' }
  if (finding.target_id) {
    const action = finding.rule === 'abnormal_container' ? 'logs' : 'locate'
    return containerLocation(getTargetNodeId(), finding.target_id, finding.target_name, action)
  }
  return { path: '/containers' }
}

async function runAudit() {
  controller?.abort()
  const next = new AbortController()
  controller = next
  const seq = ++runSeq
  running.value = true
  failed.value = false
  try {
    const data = await insightsApi.healthAudit(next.signal)
    if (seq !== runSeq) return
    report.value = data
  } catch {
    if (seq !== runSeq || next.signal.aborted) return
    failed.value = true
  } finally {
    if (seq === runSeq) running.value = false
  }
}

watch(getTargetNodeId, () => {
  controller?.abort()
  report.value = null
  failed.value = false
})

onUnmounted(() => {
  controller?.abort()
})
</script>

<template>
  <Card data-testid="health-audit-card">
    <CardHeader class="flex flex-row flex-wrap items-start justify-between gap-2 pb-3">
      <div class="space-y-1 min-w-0">
        <CardTitle class="text-base flex items-center gap-2">
          <ShieldCheck v-if="!report || report.summary.high === 0" class="size-4 text-emerald-600 dark:text-emerald-400 shrink-0" />
          <ShieldAlert v-else class="size-4 text-destructive shrink-0" />
          <span class="truncate">{{ t('insights.auditTitle') }}</span>
          <Badge v-if="report" :variant="scoreVariant" class="font-mono text-xs tabular-nums">
            {{ report.score }} / 100
          </Badge>
        </CardTitle>
        <CardDescription class="text-xs">
          {{ t('insights.auditSubtitle') }}
        </CardDescription>
      </div>

      <Button
        type="button"
        size="sm"
        variant="outline"
        :disabled="running"
        data-testid="run-health-audit"
        @click="runAudit"
      >
        <Loader2 v-if="running" class="size-3.5 animate-spin" />
        {{ running ? t('insights.auditing') : t('insights.runAudit') }}
      </Button>
    </CardHeader>

    <CardContent>
      <div v-if="failed" class="rounded-md border border-dashed py-8 text-center text-xs text-destructive">
        {{ t('insights.auditFailed') }}
      </div>
      <div v-else-if="!report" class="rounded-md border border-dashed py-8 text-center text-xs text-muted-foreground">
        {{ t('insights.auditIdle') }}
      </div>
      <div v-else class="space-y-3">
        <div class="flex flex-wrap items-center gap-2 text-xs">
          <Badge variant="destructive">{{ t('insights.severity.high') }}: {{ report.summary.high }}</Badge>
          <Badge variant="warning">{{ t('insights.severity.medium') }}: {{ report.summary.medium }}</Badge>
          <Badge variant="secondary">{{ t('insights.severity.low') }}: {{ report.summary.low }}</Badge>
          <span class="text-muted-foreground ml-auto tabular-nums">
            {{ t('insights.scannedContainers', { count: report.scanned_containers }) }}
          </span>
        </div>

        <div
          v-if="report.findings.length === 0"
          class="flex items-center justify-center gap-2 rounded-md border border-emerald-500/20 bg-emerald-500/10 py-6 text-xs text-emerald-700 dark:text-emerald-300"
        >
          <CheckCircle2 class="size-4" />
          <span>{{ t('insights.auditClean') }}</span>
        </div>

        <div v-else class="max-h-[260px] overflow-y-auto space-y-2 pr-1">
          <div
            v-for="finding in report.findings"
            :key="finding.id"
            class="flex items-start justify-between gap-2 rounded-md border bg-muted/20 p-2.5 text-xs"
          >
            <div class="min-w-0 space-y-1">
              <div class="flex flex-wrap items-center gap-1.5">
                <Badge :variant="severityVariant(finding.severity)" class="text-[10px]">
                  {{ severityLabel(finding.severity) }}
                </Badge>
                <span class="font-medium break-words">{{ findingTitle(finding) }}</span>
              </div>
              <p v-if="finding.resource_type === 'container' && finding.target_id" class="font-mono text-[11px] text-muted-foreground break-all">
                {{ finding.detail }}
              </p>
            </div>
            <Button variant="ghost" size="sm" class="h-6 px-2 text-xs shrink-0" as-child>
              <RouterLink :to="findingLink(finding)">
                {{ t('insights.inspectTarget') }}
                <ExternalLink class="size-3" />
              </RouterLink>
            </Button>
          </div>
        </div>
      </div>
    </CardContent>
  </Card>
</template>
