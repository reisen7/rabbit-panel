import { afterEach, describe, expect, it, vi } from 'vitest'
import { flushPromises, mount } from '@vue/test-utils'
import { insightsApi, sortTopContainers, type TopContainerStat } from '@/features/dashboard/api'
import TopContainersCard from '@/features/dashboard/components/TopContainersCard.vue'
import HealthAuditCard from '@/features/dashboard/components/HealthAuditCard.vue'

afterEach(() => {
  vi.restoreAllMocks()
})

const sampleItems: TopContainerStat[] = [
  { id: 'c1', name: 'cpu-hog', image: 'app:1', cpu_percent: 82.4, memory_usage: 50 << 20, memory_limit: 512 << 20, memory_percent: 10, has_memory_limit: true },
  { id: 'c2', name: 'mem-hog', image: 'db:1', cpu_percent: 12.1, memory_usage: 450 << 20, memory_limit: 512 << 20, memory_percent: 88, has_memory_limit: true },
  { id: 'c3', name: 'idle', image: 'nginx', cpu_percent: 0.2, memory_usage: 10 << 20, memory_limit: 0, memory_percent: 0, has_memory_limit: false },
]

describe('sortTopContainers', () => {
  it('ranks by CPU or memory independently and limits output', () => {
    expect(sortTopContainers(sampleItems, 'cpu', 2).map((x) => x.name)).toEqual(['cpu-hog', 'mem-hog'])
    expect(sortTopContainers(sampleItems, 'memory', 2).map((x) => x.name)).toEqual(['mem-hog', 'cpu-hog'])
  })
})

describe('TopContainersCard', () => {
  it('loads top containers and switches sort metric without re-fetching', async () => {
    const spy = vi.spyOn(insightsApi, 'topContainers').mockResolvedValue({
      items: sampleItems,
      total_running: 3,
      sampled_at: '2026-12-25T00:00:00Z',
    })

    const wrapper = mount(TopContainersCard, {
      global: { stubs: { RouterLink: { props: ['to'], template: '<a><slot /></a>' } } },
    })
    await flushPromises()

    expect(spy).toHaveBeenCalledTimes(1)
    expect(wrapper.text().indexOf('cpu-hog')).toBeLessThan(wrapper.text().indexOf('mem-hog'))

    await wrapper.find('[data-testid="top-metric-memory"]').trigger('click')
    await flushPromises()
    expect(spy).toHaveBeenCalledTimes(1)
    expect(wrapper.text().indexOf('mem-hog')).toBeLessThan(wrapper.text().indexOf('cpu-hog'))
  })
})

describe('HealthAuditCard', () => {
  it('runs pure-rule health audit on click and renders score and findings', async () => {
    vi.spyOn(insightsApi, 'healthAudit').mockResolvedValue({
      score: 79,
      summary: { high: 1, medium: 1, low: 0, total: 2 },
      scanned_containers: 4,
      scanned_at: '2026-12-25T00:00:00Z',
      findings: [
        {
          id: 'public_db_port:c1',
          rule: 'public_db_port',
          severity: 'high',
          resource_type: 'container',
          target_id: 'c1',
          target_name: 'mysql',
          detail: '0.0.0.0:3306->3306/tcp (MySQL)',
        },
        {
          id: 'no_memory_limit:c1',
          rule: 'no_memory_limit',
          severity: 'medium',
          resource_type: 'container',
          target_id: 'c1',
          target_name: 'mysql',
          detail: 'memory=unlimited',
        },
      ],
    })

    const wrapper = mount(HealthAuditCard, {
      global: { stubs: { RouterLink: { props: ['to'], template: '<a><slot /></a>' } } },
    })
    await wrapper.find('[data-testid="run-health-audit"]').trigger('click')
    await flushPromises()

    expect(wrapper.text()).toContain('79 / 100')
    expect(wrapper.text()).toContain('mysql')
    expect(wrapper.text()).toContain('0.0.0.0:3306->3306/tcp (MySQL)')
  })
})
