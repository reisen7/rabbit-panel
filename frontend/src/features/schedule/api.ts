import request from '@/utils/request'
import type { Run, Task, TaskInput, Timing } from './types'

const base = '/schedules'

export const schedules = {
  async list() {
    const { data } = await request.get<Task[]>(base, { params: { _t: Date.now() } })
    return data
  },
  async preview(rule: Timing) {
    const { data } = await request.post<{ nextAt: number }>(`${base}/preview`, rule, { suppressErrorMessage: true })
    return data.nextAt
  },
  async save(id: number | undefined, input: TaskInput) {
    if (id) await request.put(`${base}/${id}`, input)
    else await request.post(base, input)
  },
  async toggle(task: Task) {
    await request.patch(`${base}/${task.id}`, { revision: task.revision, enabled: !task.enabled })
  },
  async run(task: Task) {
    await request.post(`${base}/${task.id}/run`, { revision: task.revision })
  },
  async remove(task: Task) {
    await request.delete(`${base}/${task.id}`, { params: { revision: task.revision } })
  },
  async history(id: number) {
    const { data } = await request.get<Run[]>(`${base}/${id}/history`, { params: { _t: Date.now() } })
    return data
  },
}
