import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { createPinia, disposePinia, setActivePinia } from 'pinia'
import { flushPromises, mount, type VueWrapper } from '@vue/test-utils'
import request, { handleUnauthorized } from '@/utils/request'
import { useI18n } from '@/composables/useI18n'
import { setTargetNodeId } from '@/features/node/targetNode'
import {
  escapeHtml,
  formatHistoryAxisLabel,
  formatTimestampLocal,
  systemApi,
  type MetricsHistoryRange,
  type SystemMetricPoint,
  type SystemMetricsHistory,
} from '@/features/dashboard/api'
import type { SystemStats } from '@/features/dashboard/types'
import Dashboard from '@/features/dashboard/Dashboard.vue'

const charts = vi.hoisted(() => ({
  init: vi.fn(() => ({ setOption: vi.fn(), clear: vi.fn(), dispose: vi.fn(), resize: vi.fn() })),
  graphic: { LinearGradient: class {} },
}))

vi.mock('@/features/dashboard/charts', () => charts)
vi.mock('@/utils/request', () => ({
  default: { get: vi.fn(), post: vi.fn() },
  handleUnauthorized: vi.fn(),
}))
vi.mock('vue-router', () => ({ useRouter: () => ({ push: vi.fn() }) }))
vi.mock('@/features/update/components/UpdateBanner.vue', () => ({ default: { template: '<div />' } }))
vi.mock('@/features/dashboard/components/NodeTopologyCard.vue', () => ({ default: { template: '<div />' } }))
vi.mock('@/features/dashboard/components/TopContainersCard.vue', () => ({ default: { template: '<div />' } }))
vi.mock('@/features/dashboard/components/HealthAuditCard.vue', () => ({ default: { template: '<div />' } }))
vi.mock('@/features/dashboard/components/DiskUsageCard.vue', () => ({ default: { template: '<div />' } }))
vi.mock('@/features/container/api', () => ({ containerApi: { list: async () => [] } }))
vi.mock('@/composables/useTheme', async () => {
  const { ref } = await import('vue')
  return { useTheme: () => ({ theme: ref('light') }) }
})

const getMock = vi.mocked(request.get)

const liveSample: SystemStats = {
  cpu: 32,
  memory: 15,
  memoryUsed: 15,
  memoryTotal: 100,
  disk: 50,
  diskUsed: 50,
  diskTotal: 100,
  time: '2026-12-17 12:34:56',
}

let pinia: ReturnType<typeof createPinia>
let activeWrapper: VueWrapper | null = null

beforeEach(() => {
  pinia = createPinia()
  setActivePinia(pinia)
  charts.init.mockClear()
  getMock.mockReset()
  vi.mocked(handleUnauthorized).mockReset()
  vi.spyOn(systemApi, 'stats').mockResolvedValue(liveSample)
})

afterEach(() => {
  activeWrapper?.unmount()
  activeWrapper = null
  disposePinia(pinia)
  setTargetNodeId('')
  vi.restoreAllMocks()
})

function historyPayload(
  range: MetricsHistoryRange,
  points: Array<Partial<SystemMetricPoint>>,
): SystemMetricsHistory {
  return {
    range,
    intervalSeconds: 30,
    points: points.map((point, index) => ({
      timestamp: point.timestamp ?? index,
      time: point.time ?? '2026-12-17 12:00:00',
      cpu: point.cpu ?? 0,
      memory: point.memory ?? 0,
      disk: point.disk ?? 0,
      memoryUsed: point.memoryUsed ?? 0,
      memoryTotal: point.memoryTotal ?? 0,
      diskUsed: point.diskUsed ?? 0,
      diskTotal: point.diskTotal ?? 0,
    })),
  }
}

function lineChartMock() {
  const result = charts.init.mock.results[0]
  if (!result || result.type !== 'return') throw new Error('line chart not initialized')
  return result.value
}

async function renderDashboard() {
  activeWrapper = mount(Dashboard)
  await new Promise(resolve => setTimeout(resolve, 120))
  await flushPromises()
  return activeWrapper
}

describe('formatHistoryAxisLabel', () => {
  it('formats live labels with seconds and strips the date', () => {
    expect(formatHistoryAxisLabel('2026-12-17 12:34:56', 'live')).toBe('12:34:56')
    expect(formatHistoryAxisLabel('12:34:56', 'live')).toBe('12:34:56')
    expect(formatHistoryAxisLabel('12:34', 'live')).toBe('12:34:00')
  })

  it('formats 1h and 6h labels as hours and minutes, and 24h with month-day', () => {
    expect(formatHistoryAxisLabel('2026-12-17 12:34:56', '1h')).toBe('12:34')
    expect(formatHistoryAxisLabel('2026-12-17 12:34:56', '6h')).toBe('12:34')
    expect(formatHistoryAxisLabel('2026-12-17 12:34:56', '24h')).toBe('12-17 12:34')
  })

  it('handles empty and unexpected strings safely', () => {
    expect(formatHistoryAxisLabel('', 'live')).toBe('')
    expect(formatHistoryAxisLabel('', '1h')).toBe('')
    expect(formatHistoryAxisLabel('', '24h')).toBe('')
    expect(formatHistoryAxisLabel('bad', 'live')).toBe('bad')
    expect(formatHistoryAxisLabel('bad', '1h')).toBe('bad')
    expect(formatHistoryAxisLabel('bad', '6h')).toBe('bad')
    expect(formatHistoryAxisLabel('bad', '24h')).toBe('bad')
  })
})

describe('formatTimestampLocal and escapeHtml', () => {
  it('formats valid unix seconds deterministically as YYYY-MM-DD HH:mm:ss', () => {
    expect(formatTimestampLocal(1700000000)).toMatch(/^\d{4}-\d{2}-\d{2} \d{2}:\d{2}:\d{2}$/)
    expect(formatTimestampLocal(1700000000)).toBe(formatTimestampLocal(1700000000))
    expect(formatTimestampLocal(0)).toBe('')
    expect(formatTimestampLocal(-1)).toBe('')
    expect(formatTimestampLocal(Number.NaN)).toBe('')
    expect(formatTimestampLocal(Number.POSITIVE_INFINITY)).toBe('')
  })

  it('escapes HTML special characters', () => {
    expect(escapeHtml(`&<>"'`)).toBe('&amp;&lt;&gt;&quot;&#39;')
    expect(escapeHtml('<img src=x onerror=alert(1)>')).toBe('&lt;img src=x onerror=alert(1)&gt;')
  })
})

describe('systemApi.history', () => {
  it('requests the selected range for the target node and normalizes points', async () => {
    setTargetNodeId('worker-1')
    const signal = new AbortController().signal
    getMock.mockResolvedValueOnce({
      data: {
        range: '6h',
        intervalSeconds: 30,
        points: [{
          timestamp: 1700000000,
          time: '2026-12-17 12:34:56',
          cpu: 12.5,
          memory: 30,
          disk: 44,
          memoryUsed: 3,
          memoryTotal: 10,
          diskUsed: 22,
          diskTotal: 50,
        }],
      },
    })

    await expect(systemApi.history('6h', signal)).resolves.toEqual({
      range: '6h',
      intervalSeconds: 30,
      points: [{
        timestamp: 1700000000,
        time: formatTimestampLocal(1700000000),
        cpu: 12.5,
        memory: 30,
        disk: 44,
        memoryUsed: 3,
        memoryTotal: 10,
        diskUsed: 22,
        diskTotal: 50,
      }],
    })
    expect(getMock).toHaveBeenCalledWith('/system/stats/history', {
      headers: { 'X-Target-Node': 'worker-1' },
      params: { range: '6h', _t: expect.any(Number) },
      signal,
      suppressErrorMessage: true,
    })
  })

  it('falls back to empty points and the requested range on incomplete responses', async () => {
    setTargetNodeId('')
    getMock.mockResolvedValueOnce({ data: { points: null, range: 'unknown' } })

    await expect(systemApi.history('1h')).resolves.toEqual({
      range: '1h',
      intervalSeconds: 0,
      points: [],
    })
    expect(getMock).toHaveBeenLastCalledWith('/system/stats/history', {
      headers: {},
      params: { range: '1h', _t: expect.any(Number) },
      signal: undefined,
      suppressErrorMessage: true,
    })
  })

  it('ignores malicious worker time strings and drops points without finite positive timestamps', async () => {
    setTargetNodeId('worker-xss')
    getMock.mockResolvedValueOnce({
      data: {
        range: '1h',
        intervalSeconds: 30,
        points: [
          {
            timestamp: 1700000000,
            time: '<img src=x onerror=alert(1)>',
            cpu: 1, memory: 2, disk: 3,
            memoryUsed: 0, memoryTotal: 0, diskUsed: 0, diskTotal: 0,
          },
          {
            timestamp: 0,
            time: '<script>alert(2)</script>',
            cpu: 4, memory: 5, disk: 6,
            memoryUsed: 0, memoryTotal: 0, diskUsed: 0, diskTotal: 0,
          },
          {
            timestamp: 'not-a-number' as unknown as number,
            time: '2026-12-17 12:00:00',
            cpu: 7, memory: 8, disk: 9,
            memoryUsed: 0, memoryTotal: 0, diskUsed: 0, diskTotal: 0,
          },
          {
            timestamp: -5,
            time: '2026-12-17 12:00:00',
            cpu: 10, memory: 11, disk: 12,
            memoryUsed: 0, memoryTotal: 0, diskUsed: 0, diskTotal: 0,
          },
        ],
      },
    })

    const result = await systemApi.history('1h')
    expect(result.points).toHaveLength(1)
    expect(result.points[0]?.timestamp).toBe(1700000000)
    expect(result.points[0]?.time).toBe(formatTimestampLocal(1700000000))
    expect(result.points[0]?.time).toMatch(/^\d{4}-\d{2}-\d{2} \d{2}:\d{2}:\d{2}$/)
    expect(JSON.stringify(result)).not.toContain('onerror')
    expect(JSON.stringify(result)).not.toContain('<script')
  })

  it('delegates 401 responses to handleUnauthorized', async () => {
    const unauthorized = { isAxiosError: true, response: { status: 401 } }
    getMock.mockRejectedValueOnce(unauthorized)

    await expect(systemApi.history('24h')).rejects.toBe(unauthorized)
    expect(handleUnauthorized).toHaveBeenCalledTimes(1)
  })
})

describe('Dashboard resource history chart', () => {
  it('switches live -> 1h -> 24h -> live and plots CPU, memory and disk series', async () => {
    const { t } = useI18n()
    const historySpy = vi.spyOn(systemApi, 'history')
      .mockResolvedValueOnce(historyPayload('1h', [
        { time: '2026-12-17 12:00:00', cpu: 10, memory: 20, disk: 30 },
        { time: '2026-12-17 12:01:00', cpu: 15, memory: 25, disk: 35 },
      ]))
      .mockResolvedValueOnce(historyPayload('24h', [
        { time: '2026-12-17 12:00:00', cpu: 40, memory: 50, disk: 60 },
      ]))
    const wrapper = await renderDashboard()
    const line = lineChartMock()

    expect(wrapper.find('[data-testid="metrics-history-refresh"]').exists()).toBe(false)
    expect(line.setOption.mock.lastCall[0].series.map((series: { name: string }) => series.name)).toEqual([
      'CPU',
      t('system.memory'),
      t('system.disk'),
    ])
    expect(line.setOption.mock.lastCall[0].xAxis.data).toEqual(['12:34:56'])
    expect(line.setOption.mock.lastCall[0].series.map((series: { data: number[] }) => series.data)).toEqual([
      [32],
      [15],
      [50],
    ])

    await wrapper.get('[data-testid="metrics-range-1h"]').trigger('click')
    await flushPromises()
    expect(historySpy).toHaveBeenCalledTimes(1)
    expect(historySpy).toHaveBeenCalledWith('1h', expect.any(AbortSignal))
    expect(wrapper.find('[data-testid="metrics-history-refresh"]').exists()).toBe(true)
    expect(line.setOption.mock.lastCall[0].xAxis.data).toEqual(['12:00', '12:01'])
    expect(line.setOption.mock.lastCall[0].series.map((series: { data: number[] }) => series.data)).toEqual([
      [10, 15],
      [20, 25],
      [30, 35],
    ])

    await wrapper.get('[data-testid="metrics-range-24h"]').trigger('click')
    await flushPromises()
    expect(historySpy).toHaveBeenCalledTimes(2)
    expect(historySpy).toHaveBeenLastCalledWith('24h', expect.any(AbortSignal))
    expect(line.setOption.mock.lastCall[0].xAxis.data).toEqual(['12-17 12:00'])
    expect(line.setOption.mock.lastCall[0].series[2].data).toEqual([60])

    await wrapper.get('[data-testid="metrics-range-live"]').trigger('click')
    await flushPromises()
    expect(historySpy).toHaveBeenCalledTimes(2)
    expect(wrapper.find('[data-testid="metrics-history-refresh"]').exists()).toBe(false)
    expect(line.setOption.mock.lastCall[0].xAxis.data).toEqual(['12:34:56'])
    expect(line.setOption.mock.lastCall[0].series[0].data).toEqual([32])
  })

  it('escapes HTML payloads in ECharts tooltip axisValue and seriesName', async () => {
    await renderDashboard()
    const line = lineChartMock()
    const formatter = line.setOption.mock.lastCall[0].tooltip.formatter as (params: unknown) => string
    expect(typeof formatter).toBe('function')

    const html = formatter([
      {
        axisValue: '<img src=x onerror=alert(1)>',
        seriesName: '<script>alert(2)</script>',
        value: 12.34,
        color: '#3b82f6',
        marker: '<img src=x onerror=alert(3)>',
      },
      {
        axisValue: '<img src=x onerror=alert(1)>',
        seriesName: 'CPU" onmouseover="alert(4)',
        value: Number.NaN,
        color: 'red;background:url(javascript:alert(5))',
        marker: '<img src=x onerror=alert(6)>',
      },
    ])

    expect(html).not.toContain('<img')
    expect(html).not.toContain('<script')
    expect(html).not.toContain('javascript:')
    expect(html).not.toContain('onmouseover="')
    expect(html).toContain('&lt;img src=x onerror=alert(1)&gt;')
    expect(html).toContain('&lt;script&gt;alert(2)&lt;/script&gt;')
    expect(html).toContain('CPU&quot; onmouseover=&quot;alert(4)')
    expect(html).toContain('12.3%')
    expect(html).toContain('0.0%')
  })

  it('re-fetches on node switch, aborts the previous request and ignores stale responses', async () => {
    setTargetNodeId('main')
    let resolveMain!: (value: SystemMetricsHistory) => void
    let resolveEdge!: (value: SystemMetricsHistory) => void
    const historySpy = vi.spyOn(systemApi, 'history')
      .mockImplementationOnce(() => new Promise(resolve => { resolveMain = resolve }))
      .mockImplementationOnce(() => new Promise(resolve => { resolveEdge = resolve }))
    const wrapper = await renderDashboard()
    const line = lineChartMock()

    await wrapper.get('[data-testid="metrics-range-1h"]').trigger('click')
    await flushPromises()
    expect(historySpy).toHaveBeenCalledTimes(1)
    const firstSignal = historySpy.mock.calls[0]?.[1]
    expect(firstSignal?.aborted).toBe(false)

    setTargetNodeId('edge')
    await flushPromises()
    expect(historySpy).toHaveBeenCalledTimes(2)
    expect(historySpy).toHaveBeenLastCalledWith('1h', expect.any(AbortSignal))
    expect(firstSignal?.aborted).toBe(true)

    resolveEdge(historyPayload('1h', [{ time: '2026-01-02 05:06:07', cpu: 88, memory: 77, disk: 66 }]))
    await flushPromises()
    expect(line.setOption.mock.lastCall[0].xAxis.data).toEqual(['05:06'])
    expect(line.setOption.mock.lastCall[0].series[0].data).toEqual([88])

    resolveMain(historyPayload('1h', [{ time: '2026-01-02 04:00:00', cpu: 11, memory: 22, disk: 33 }]))
    await flushPromises()
    expect(line.setOption.mock.lastCall[0].xAxis.data).toEqual(['05:06'])
    expect(line.setOption.mock.lastCall[0].series[0].data).toEqual([88])
  })

  it('shows an inline empty state without removing the chart container', async () => {
    const { t } = useI18n()
    vi.spyOn(systemApi, 'history').mockResolvedValueOnce(historyPayload('1h', []))
    const wrapper = await renderDashboard()

    await wrapper.get('[data-testid="metrics-range-1h"]').trigger('click')
    await flushPromises()

    expect(wrapper.find('[data-testid="metrics-chart-container"]').exists()).toBe(true)
    expect(wrapper.get('[data-testid="metrics-history-empty"]').text()).toContain(
      t('dashboard.metricsHistory.empty'),
    )
    expect(lineChartMock().setOption.mock.lastCall[0].series[0].data).toEqual([])
  })

  it('shows the unsupported fallback for 404 history responses', async () => {
    const { t } = useI18n()
    vi.spyOn(systemApi, 'history').mockRejectedValueOnce({
      isAxiosError: true,
      response: { status: 404 },
    })
    const wrapper = await renderDashboard()

    await wrapper.get('[data-testid="metrics-range-6h"]').trigger('click')
    await flushPromises()

    expect(wrapper.find('[data-testid="metrics-chart-container"]').exists()).toBe(true)
    expect(wrapper.get('[data-testid="metrics-history-unsupported"]').text()).toContain(
      t('dashboard.metricsHistory.unsupported'),
    )
    expect(wrapper.find('[data-testid="metrics-history-error"]').exists()).toBe(false)
  })

  it('shows a load failure and refreshes history on demand', async () => {
    const { t } = useI18n()
    const historySpy = vi.spyOn(systemApi, 'history')
      .mockRejectedValueOnce(new Error('offline'))
      .mockResolvedValueOnce(historyPayload('1h', [
        { time: '2026-12-17 12:00:00', cpu: 5, memory: 6, disk: 7 },
      ]))
    const wrapper = await renderDashboard()

    await wrapper.get('[data-testid="metrics-range-1h"]').trigger('click')
    await flushPromises()
    expect(wrapper.get('[data-testid="metrics-history-error"]').text()).toContain(
      t('dashboard.metricsHistory.loadFailed'),
    )

    await wrapper.get('[data-testid="metrics-history-refresh"]').trigger('click')
    await flushPromises()
    expect(historySpy).toHaveBeenCalledTimes(2)
    expect(historySpy).toHaveBeenLastCalledWith('1h', expect.any(AbortSignal))
    expect(wrapper.find('[data-testid="metrics-history-error"]').exists()).toBe(false)
    expect(lineChartMock().setOption.mock.lastCall[0].series[0].data).toEqual([5])
  })
})
