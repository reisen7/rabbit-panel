<script setup lang="ts">
import { computed, onMounted, onUnmounted, ref, shallowRef, watch } from 'vue'
import { Container, Cpu, HardDrive, MemoryStick, RefreshCw } from 'lucide-vue-next'
import * as echarts from './charts'
import StatsNotice from './components/StatsNotice.vue'
import { useSystemStore } from './store'
import { systemApi, escapeHtml, formatHistoryAxisLabel, type MetricsChartRange, type MetricsHistoryRange, type SystemMetricPoint } from './api'
import { getTargetNodeId } from '@/features/node/targetNode'
import { useContainerStore } from '@/features/container/store'
import { useTheme } from '@/composables/useTheme'
import { useI18n } from '@/composables/useI18n'
import { useUpdateStore } from '@/features/update/store'
import UpdateBanner from '@/features/update/components/UpdateBanner.vue'
import NodeTopologyCard from './components/NodeTopologyCard.vue'
import TopContainersCard from './components/TopContainersCard.vue'
import HealthAuditCard from './components/HealthAuditCard.vue'
import DiskUsageCard from './components/DiskUsageCard.vue'
import { Badge } from '@/components/ui/badge'
import { Button } from '@/components/ui/button'
import { Card, CardContent, CardHeader, CardTitle } from '@/components/ui/card'
import { Progress } from '@/components/ui/progress'

const { t } = useI18n()
const { theme } = useTheme()
const updateStore = useUpdateStore()
const systemStore = useSystemStore()
const containerStore = useContainerStore()

const lineChartRef = ref<HTMLElement | null>(null)
const pieChartRef = ref<HTMLElement | null>(null)
const gaugeChartRef = ref<HTMLElement | null>(null)
const lineChart = shallowRef<echarts.ECharts | null>(null)
const pieChart = shallowRef<echarts.ECharts | null>(null)
const gaugeChart = shallowRef<echarts.ECharts | null>(null)

type HistoryStatus = 'idle' | 'ready' | 'empty' | 'unsupported' | 'failed'

const chartRange = ref<MetricsChartRange>('live')
const historyPoints = ref<SystemMetricPoint[]>([])
const historyLoading = ref(false)
const historyStatus = ref<HistoryStatus>('idle')

let historyController: AbortController | null = null
let historyRequestSeq = 0

const rangeOptions = computed<Array<{ value: MetricsChartRange; label: string }>>(() => [
  { value: 'live', label: t('dashboard.metricsHistory.live') },
  { value: '1h', label: t('dashboard.metricsHistory.range1h') },
  { value: '6h', label: t('dashboard.metricsHistory.range6h') },
  { value: '24h', label: t('dashboard.metricsHistory.range24h') },
])

const isHistorical = computed(() => chartRange.value !== 'live')

const chartPoints = computed<SystemMetricPoint[]>(() => {
  if (chartRange.value !== 'live') return historyPoints.value
  return systemStore.history.map((sample, index) => ({
    timestamp: index,
    time: sample.time,
    cpu: sample.cpu,
    memory: sample.memory,
    disk: sample.disk,
    memoryUsed: sample.memoryUsed,
    memoryTotal: sample.memoryTotal,
    diskUsed: sample.diskUsed,
    diskTotal: sample.diskTotal,
  }))
})

const chartOverlay = computed<{ testId: string; text: string } | null>(() => {
  if (!isHistorical.value) return null
  if (historyLoading.value) return { testId: 'metrics-history-loading', text: t('common.loading') }
  if (historyStatus.value === 'unsupported') {
    return { testId: 'metrics-history-unsupported', text: t('dashboard.metricsHistory.unsupported') }
  }
  if (historyStatus.value === 'failed') {
    return { testId: 'metrics-history-error', text: t('dashboard.metricsHistory.loadFailed') }
  }
  if (historyStatus.value === 'empty') {
    return { testId: 'metrics-history-empty', text: t('dashboard.metricsHistory.empty') }
  }
  return null
})

const chartPalette = computed(() => {
  const isDark = theme.value === 'dark'
  return {
    text: isDark ? '#a1a1aa' : '#71717a',
    strongText: isDark ? '#fafafa' : '#18181b',
    splitLine: isDark ? 'rgba(255,255,255,0.08)' : 'rgba(0,0,0,0.06)',
    cardBorder: isDark ? '#27272a' : '#ffffff',
    track: isDark ? 'rgba(255,255,255,0.1)' : '#e4e4e7',
    empty: isDark ? '#3f3f46' : '#e4e4e7',
  }
})

function formatSize(kb: number): string {
  if (kb === 0) return '0 B'
  const gb = kb / 1024 / 1024
  if (gb >= 1) return `${gb.toFixed(1)} GB`
  const mb = kb / 1024
  if (mb >= 1) return `${mb.toFixed(1)} MB`
  return `${kb.toFixed(0)} KB`
}

function initLineChart() {
  if (!lineChartRef.value) return
  lineChart.value = echarts.init(lineChartRef.value)
  updateLineChart()
}

function lineSeries(name: string, data: number[], color: string, rgb: string) {
  return {
    name,
    type: 'line' as const,
    smooth: true,
    showSymbol: data.length === 1,
    data,
    itemStyle: { color },
    areaStyle: {
      color: new echarts.graphic.LinearGradient(0, 0, 0, 1, [
        { offset: 0, color: `rgba(${rgb},0.28)` },
        { offset: 1, color: `rgba(${rgb},0.02)` },
      ]),
    },
  }
}

function updateLineChart() {
  if (!lineChart.value) return
  const colors = chartPalette.value
  const points = chartPoints.value
  const range = chartRange.value
  const option: echarts.EChartsOption = {
    tooltip: {
      trigger: 'axis',
      formatter: (params: unknown) => {
        if (!Array.isArray(params) || params.length === 0) return ''
        const first = params[0] as { axisValue?: unknown }
        const axisValue = typeof first?.axisValue === 'string' ? first.axisValue : String(first?.axisValue ?? '')
        let result = escapeHtml(axisValue)
        params.forEach((item: { color?: unknown; seriesName?: unknown; value?: unknown }) => {
          const color = typeof item.color === 'string' && /^#[0-9a-fA-F]{3,8}$/.test(item.color) ? item.color : null
          const marker = color
            ? `<span style="display:inline-block;margin-right:4px;border-radius:10px;width:10px;height:10px;background-color:${color};"></span>`
            : ''
          const seriesName = typeof item.seriesName === 'string' ? item.seriesName : String(item.seriesName ?? '')
          const value = typeof item.value === 'number' && Number.isFinite(item.value) ? item.value : 0
          result += `<br/>${marker}${escapeHtml(seriesName)}: ${value.toFixed(1)}%`
        })
        return result
      },
    },
    legend: {
      data: ['CPU', t('system.memory'), t('system.disk')],
      bottom: 0,
      textStyle: { color: colors.text, fontSize: 12 },
    },
    grid: { left: '3%', right: '4%', bottom: '15%', top: '10%', containLabel: true },
    xAxis: {
      type: 'category',
      boundaryGap: false,
      data: points.map(point => escapeHtml(formatHistoryAxisLabel(point.time, range))),
      axisLabel: { fontSize: 10, rotate: 30, color: colors.text },
      axisLine: { lineStyle: { color: colors.splitLine } },
    },
    yAxis: {
      type: 'value',
      min: 0,
      max: 100,
      axisLabel: { formatter: '{value}%', color: colors.text, fontSize: 11 },
      splitLine: { lineStyle: { color: colors.splitLine } },
    },
    series: [
      lineSeries('CPU', points.map(point => point.cpu), '#3b82f6', '59,130,246'),
      lineSeries(t('system.memory'), points.map(point => point.memory), '#10b981', '16,185,129'),
      lineSeries(t('system.disk'), points.map(point => point.disk), '#f59e0b', '245,158,11'),
    ],
  }
  lineChart.value.setOption(option, true)
}

function cancelHistoryRequest() {
  historyController?.abort()
  historyController = null
  historyRequestSeq += 1
  historyLoading.value = false
}

async function loadHistory(range: MetricsHistoryRange) {
  historyController?.abort()
  const controller = new AbortController()
  historyController = controller
  const seq = ++historyRequestSeq
  historyLoading.value = true
  historyStatus.value = 'idle'
  try {
    const data = await systemApi.history(range, controller.signal)
    if (seq !== historyRequestSeq || controller.signal.aborted) return
    historyPoints.value = data.points
    historyStatus.value = data.points.length === 0 ? 'empty' : 'ready'
  } catch (error) {
    if (seq !== historyRequestSeq || controller.signal.aborted) return
    const status = (error as { response?: { status?: number } } | null)?.response?.status
    historyPoints.value = []
    historyStatus.value = status === 404 ? 'unsupported' : 'failed'
  } finally {
    if (seq === historyRequestSeq) {
      historyLoading.value = false
      historyController = null
    }
  }
}

function refreshHistory() {
  if (chartRange.value === 'live') return
  void loadHistory(chartRange.value)
}

function initPieChart() {
  if (!pieChartRef.value) return
  pieChart.value = echarts.init(pieChartRef.value)
  updatePieChart()
}

function updatePieChart() {
  if (!pieChart.value) return
  const colors = chartPalette.value
  const stats = containerStats.value
  const pieData = [
    { value: stats.running, name: t('container.running'), itemStyle: { color: '#10b981' } },
    { value: stats.stopped, name: t('container.stopped'), itemStyle: { color: '#ef4444' } },
    { value: stats.paused, name: t('container.paused'), itemStyle: { color: '#f59e0b' } },
  ]
  const displayData = pieData.filter((item) => item.value > 0)
  if (displayData.length === 0) {
    displayData.push({ value: 1, name: 'No Containers', itemStyle: { color: colors.empty } })
  }

  const option: echarts.EChartsOption = {
    tooltip: { trigger: 'item', formatter: '{b}: {c} ({d}%)' },
    legend: {
      bottom: 0,
      itemWidth: 10,
      itemHeight: 10,
      textStyle: { color: colors.text, fontSize: 12 },
      data: pieData.map((item) => item.name),
    },
    series: [
      {
        type: 'pie',
        radius: ['45%', '72%'],
        center: ['50%', '44%'],
        itemStyle: { borderRadius: 6, borderColor: colors.cardBorder, borderWidth: 2 },
        label: {
          show: true,
          position: 'center',
          formatter: () => `${stats.total}\nContainers`,
          fontSize: 15,
          fontWeight: 'bold',
          color: colors.strongText,
        },
        data: displayData,
      },
    ],
  }
  pieChart.value.setOption(option)
}

function initGaugeChart() {
  if (!gaugeChartRef.value) return
  gaugeChart.value = echarts.init(gaugeChartRef.value)
  updateGaugeChart()
}

function updateGaugeChart() {
  if (!gaugeChart.value) return
  const colors = chartPalette.value
  if (!systemStore.hasStats) {
    gaugeChart.value.clear()
    return
  }
  const diskValue = systemStore.stats.disk
  const option: echarts.EChartsOption = {
    series: [
      {
        type: 'gauge',
        startAngle: 200,
        endAngle: -20,
        min: 0,
        max: 100,
        itemStyle: { color: diskValue >= 90 ? '#ef4444' : diskValue >= 70 ? '#f59e0b' : '#10b981' },
        progress: { show: true, width: 18, roundCap: true },
        pointer: { show: false },
        axisLine: { roundCap: true, lineStyle: { width: 18, color: [[1, colors.track]] } },
        axisTick: { show: false },
        splitLine: { show: false },
        axisLabel: { show: false },
        title: { show: true, offsetCenter: [0, '30%'], fontSize: 13, color: colors.text },
        detail: {
          valueAnimation: true,
          offsetCenter: [0, '-10%'],
          fontSize: 28,
          fontWeight: 'bold',
          formatter: (val: number) => `${Number(val).toFixed(1)}%`,
          color: colors.strongText,
        },
        data: [{ value: diskValue, name: `${t('system.disk')} ${t('system.usage')}` }],
      },
    ],
  }
  gaugeChart.value.setOption(option)
}

function handleResize() {
  lineChart.value?.resize()
  pieChart.value?.resize()
  gaugeChart.value?.resize()
}

function getProgressIndicatorClass(percent: number): string {
  if (percent >= 90) return 'bg-destructive'
  if (percent >= 70) return 'bg-amber-500'
  return 'bg-emerald-500'
}

const containerStats = computed(() => {
  const containers = containerStore.containers
  const running = containers.filter((c) => c.state === 'running').length
  const paused = containers.filter((c) => c.state === 'paused').length
  const stopped = containers.filter((c) => c.state !== 'running' && c.state !== 'paused').length
  return { total: containers.length, running, stopped, paused }
})

let initChartsTimer: ReturnType<typeof setTimeout> | null = null

onMounted(() => {
  systemStore.startPolling()
  containerStore.fetchContainers()
  initChartsTimer = setTimeout(() => {
    initChartsTimer = null
    initLineChart()
    initPieChart()
    initGaugeChart()
  }, 100)
  window.addEventListener('resize', handleResize)
})

onUnmounted(() => {
  systemStore.stopPolling()
  cancelHistoryRequest()
  if (initChartsTimer) clearTimeout(initChartsTimer)
  window.removeEventListener('resize', handleResize)
  lineChart.value?.dispose()
  pieChart.value?.dispose()
  gaugeChart.value?.dispose()
})

watch(() => containerStore.containers, () => updatePieChart(), { deep: true })
watch(() => systemStore.history, () => updateGaugeChart())
watch([chartPoints, chartRange], () => updateLineChart())
watch(chartRange, (next) => {
  historyPoints.value = []
  historyStatus.value = 'idle'
  if (next === 'live') {
    cancelHistoryRequest()
    return
  }
  void loadHistory(next)
})
watch(getTargetNodeId, () => {
  const range = chartRange.value
  if (range === 'live') return
  historyPoints.value = []
  void loadHistory(range)
})
watch(theme, () => {
  updateLineChart()
  updatePieChart()
  updateGaugeChart()
})
</script>

<template>
  <div class="space-y-5">
    <UpdateBanner @open-dialog="updateStore.openDialog" />

    <StatsNotice />
    <!-- KPI Cards -->
    <div class="grid grid-cols-1 sm:grid-cols-2 xl:grid-cols-4 gap-4">
      <Card class="gap-3 py-5">
        <CardHeader class="flex flex-row items-center justify-between space-y-0 pb-0">
          <CardTitle class="text-sm font-medium text-muted-foreground">
            CPU {{ t('system.usage') }}
          </CardTitle>
          <div class="size-8 rounded-lg bg-blue-500/10 text-blue-600 dark:text-blue-400 flex items-center justify-center">
            <Cpu class="size-4" />
          </div>
        </CardHeader>
        <CardContent class="space-y-3">
          <div class="text-2xl font-bold tracking-tight tabular-nums">
            {{ systemStore.hasStats ? systemStore.stats.cpu.toFixed(1) + '%' : '--' }}
          </div>
          <Progress
            :model-value="systemStore.stats.cpu"
            class="h-1.5"
            :indicator-class="getProgressIndicatorClass(systemStore.stats.cpu)"
          />
        </CardContent>
      </Card>

      <Card class="gap-3 py-5">
        <CardHeader class="flex flex-row items-center justify-between space-y-0 pb-0">
          <CardTitle class="text-sm font-medium text-muted-foreground">
            {{ t('system.memory') }} {{ t('system.usage') }}
          </CardTitle>
          <div class="size-8 rounded-lg bg-emerald-500/10 text-emerald-600 dark:text-emerald-400 flex items-center justify-center">
            <MemoryStick class="size-4" />
          </div>
        </CardHeader>
        <CardContent class="space-y-3">
          <div class="flex items-baseline justify-between gap-2">
            <span class="text-2xl font-bold tracking-tight tabular-nums">
              {{ systemStore.hasStats ? systemStore.stats.memory.toFixed(1) + '%' : '--' }}
            </span>
            <span v-if="systemStore.hasStats" class="text-xs text-muted-foreground tabular-nums">
              {{ formatSize(systemStore.stats.memoryUsed) }} / {{ formatSize(systemStore.stats.memoryTotal) }}
            </span>
          </div>
          <Progress
            :model-value="systemStore.stats.memory"
            class="h-1.5"
            :indicator-class="getProgressIndicatorClass(systemStore.stats.memory)"
          />
        </CardContent>
      </Card>

      <Card class="gap-3 py-5">
        <CardHeader class="flex flex-row items-center justify-between space-y-0 pb-0">
          <CardTitle class="text-sm font-medium text-muted-foreground">
            {{ t('system.disk') }} {{ t('system.usage') }}
          </CardTitle>
          <div class="size-8 rounded-lg bg-amber-500/10 text-amber-600 dark:text-amber-400 flex items-center justify-center">
            <HardDrive class="size-4" />
          </div>
        </CardHeader>
        <CardContent class="space-y-3">
          <div class="flex items-baseline justify-between gap-2">
            <span class="text-2xl font-bold tracking-tight tabular-nums">
              {{ systemStore.hasStats ? systemStore.stats.disk.toFixed(1) + '%' : '--' }}
            </span>
            <span v-if="systemStore.hasStats" class="text-xs text-muted-foreground tabular-nums">
              {{ formatSize(systemStore.stats.diskUsed) }} / {{ formatSize(systemStore.stats.diskTotal) }}
            </span>
          </div>
          <Progress
            :model-value="systemStore.stats.disk"
            class="h-1.5"
            :indicator-class="getProgressIndicatorClass(systemStore.stats.disk)"
          />
        </CardContent>
      </Card>

      <Card class="gap-3 py-5">
        <CardHeader class="flex flex-row items-center justify-between space-y-0 pb-0">
          <CardTitle class="text-sm font-medium text-muted-foreground">
            {{ t('nav.containers') }}
          </CardTitle>
          <div class="size-8 rounded-lg bg-muted text-foreground flex items-center justify-center">
            <Container class="size-4" />
          </div>
        </CardHeader>
        <CardContent class="space-y-2.5">
          <div class="text-2xl font-bold tracking-tight tabular-nums">
            {{ containerStats.running }} / {{ containerStats.total }}
          </div>
          <div class="flex flex-wrap gap-1.5">
            <Badge variant="success">{{ t('container.running') }}: {{ containerStats.running }}</Badge>
            <Badge variant="destructive">{{ t('container.stopped') }}: {{ containerStats.stopped }}</Badge>
          </div>
        </CardContent>
      </Card>
    </div>

    <!-- Cluster Node Topology (Master mode) -->
    <NodeTopologyCard />

    <!-- Top Resource Containers & Health Inspection -->
    <div class="grid grid-cols-1 lg:grid-cols-2 gap-4">
      <TopContainersCard />
      <HealthAuditCard />
    </div>

    <!-- Docker Disk Usage -->
    <DiskUsageCard />

    <!-- Charts Row 1 -->
    <div class="grid grid-cols-1 lg:grid-cols-3 gap-4">
      <Card class="lg:col-span-2">
        <CardHeader class="flex flex-row flex-wrap items-center justify-between gap-2">
          <CardTitle class="text-base">
            {{ t('dashboard.metricsHistory.title') }}
          </CardTitle>
          <div class="flex items-center gap-1.5">
            <div class="inline-flex rounded-md border p-0.5 bg-muted/40" data-testid="metrics-range-selector">
              <Button
                v-for="opt in rangeOptions"
                :key="opt.value"
                type="button"
                size="sm"
                class="h-6 px-2 text-xs"
                :variant="chartRange === opt.value ? 'default' : 'ghost'"
                :data-testid="`metrics-range-${opt.value}`"
                @click="chartRange = opt.value"
              >
                {{ opt.label }}
              </Button>
            </div>
            <Button
              v-if="isHistorical"
              type="button"
              variant="ghost"
              size="icon-sm"
              :disabled="historyLoading"
              :title="t('common.refresh')"
              data-testid="metrics-history-refresh"
              @click="refreshHistory"
            >
              <RefreshCw class="size-3.5" :class="{ 'animate-spin': historyLoading }" />
            </Button>
          </div>
        </CardHeader>
        <CardContent>
          <div class="relative w-full h-[250px]" data-testid="metrics-chart-container">
            <div ref="lineChartRef" class="w-full h-full" />
            <div
              v-if="chartOverlay"
              class="absolute inset-0 flex items-center justify-center rounded-md bg-background/70 px-4 text-center text-xs text-muted-foreground"
              :data-testid="chartOverlay.testId"
            >
              {{ chartOverlay.text }}
            </div>
          </div>
        </CardContent>
      </Card>

      <Card>
        <CardHeader>
          <CardTitle class="text-base">{{ t('nav.containers') }}</CardTitle>
        </CardHeader>
        <CardContent>
          <div ref="pieChartRef" class="w-full h-[250px]" />
        </CardContent>
      </Card>
    </div>

    <!-- Charts Row 2 -->
    <div class="grid grid-cols-1 lg:grid-cols-2 gap-4">
      <Card>
        <CardHeader>
          <CardTitle class="text-base">
            {{ t('system.disk') }} {{ t('system.usage') }}
          </CardTitle>
        </CardHeader>
        <CardContent>
          <div ref="gaugeChartRef" class="w-full h-[250px]" />
        </CardContent>
      </Card>

      <Card>
        <CardHeader>
          <CardTitle class="text-base">Server Info</CardTitle>
        </CardHeader>
        <CardContent>
          <div class="grid grid-cols-1 sm:grid-cols-2 gap-4">
            <div class="rounded-lg border bg-muted/30 p-4 space-y-1">
              <div class="text-xs text-muted-foreground">{{ t('system.serverTime') }}</div>
              <div class="text-lg font-semibold font-mono tabular-nums">
                {{ systemStore.stats.time || '--' }}
              </div>
            </div>
            <div class="rounded-lg border bg-muted/30 p-4 space-y-1">
              <div class="text-xs text-muted-foreground">Containers</div>
              <div class="text-lg font-semibold tabular-nums">{{ containerStats.total }}</div>
            </div>
            <div class="rounded-lg border bg-muted/30 p-4 space-y-1">
              <div class="text-xs text-muted-foreground">Running</div>
              <div class="text-lg font-semibold tabular-nums text-emerald-600 dark:text-emerald-400">
                {{ containerStats.running }}
              </div>
            </div>
            <div class="rounded-lg border bg-muted/30 p-4 space-y-1">
              <div class="text-xs text-muted-foreground">Stopped</div>
              <div class="text-lg font-semibold tabular-nums text-destructive">
                {{ containerStats.stopped }}
              </div>
            </div>
          </div>
        </CardContent>
      </Card>
    </div>
  </div>

</template>
