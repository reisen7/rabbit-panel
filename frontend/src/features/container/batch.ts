export type BatchAction = 'start' | 'stop' | 'restart' | 'remove'

export type BatchTarget = {
  key: string
  rowId: string
  fullId: string
  name: string
  nodeId: string
  nodeName: string
  state?: string
}

export type BatchSkipReason = 'notApplicable' | 'protected' | 'identityChanged' | 'busy' | 'unavailable' | 'unauthorized'

export type BatchItemResult =
  | { target: BatchTarget; status: 'success' }
  | { target: BatchTarget; status: 'failed'; reason: string }
  | { target: BatchTarget; status: 'skipped'; reason: BatchSkipReason }
  | { target: BatchTarget; status: 'unconfirmed'; reason: string }

export type BatchNodeSummary = {
  nodeId: string
  nodeName: string
  displayName: string
  count: number
}

export type BatchReport = {
  action: BatchAction
  total: number
  succeeded: number
  failed: number
  skipped: number
  unconfirmed: number
  results: BatchItemResult[]
  failedKeys: string[]
  succeededKeys: string[]
  unconfirmedKeys: string[]
}

export function isActionEligible(state: string, action: BatchAction): boolean {
  switch (state) {
    case 'running':
      return action === 'stop' || action === 'restart' || action === 'remove'
    case 'exited':
    case 'created':
      return action === 'start' || action === 'remove'
    case 'dead':
      return action === 'remove'
    default:
      return false
  }
}

export function summarizeTargetNodes(targets: readonly { nodeId: string; nodeName: string }[]): BatchNodeSummary[] {
  const summaries = new Map<string, BatchNodeSummary>()
  for (const target of targets) {
    const existing = summaries.get(target.nodeId)
    if (existing) {
      existing.count += 1
    } else {
      summaries.set(target.nodeId, {
        nodeId: target.nodeId,
        nodeName: target.nodeName,
        displayName: target.nodeName,
        count: 1,
      })
    }
  }
  const nameCounts = new Map<string, number>()
  for (const summary of summaries.values()) {
    nameCounts.set(summary.nodeName, (nameCounts.get(summary.nodeName) ?? 0) + 1)
  }
  for (const summary of summaries.values()) {
    if ((nameCounts.get(summary.nodeName) ?? 0) > 1) {
      summary.displayName = `${summary.nodeName} (${summary.nodeId || 'master'})`
    }
  }
  return [...summaries.values()]
}

export async function runWithConcurrency<T, R>(
  items: readonly T[],
  limit: number,
  worker: (item: T, index: number) => Promise<R>,
  shouldStop?: () => boolean,
): Promise<Array<R | undefined>> {
  const results: Array<R | undefined> = new Array(items.length).fill(undefined)
  if (items.length === 0) return results
  const concurrency = Math.max(1, Math.floor(limit))
  let nextIndex = 0
  let stopped = false
  const runOne = async (): Promise<void> => {
    while (true) {
      if (stopped) return
      if (shouldStop?.()) {
        stopped = true
        return
      }
      const index = nextIndex
      if (index >= items.length) return
      nextIndex += 1
      results[index] = await worker(items[index]!, index)
    }
  }
  const runners: Promise<void>[] = []
  const workerCount = Math.min(concurrency, items.length)
  for (let i = 0; i < workerCount; i += 1) {
    runners.push(runOne())
  }
  await Promise.all(runners)
  return results
}

export function summarizeBatchReport(action: BatchAction, results: readonly BatchItemResult[]): BatchReport {
  const report: BatchReport = {
    action,
    total: results.length,
    succeeded: 0,
    failed: 0,
    skipped: 0,
    unconfirmed: 0,
    results: [...results],
    failedKeys: [],
    succeededKeys: [],
    unconfirmedKeys: [],
  }
  for (const result of results) {
    switch (result.status) {
      case 'success':
        report.succeeded += 1
        report.succeededKeys.push(result.target.key)
        break
      case 'failed':
        report.failed += 1
        report.failedKeys.push(result.target.key)
        break
      case 'skipped':
        report.skipped += 1
        break
      case 'unconfirmed':
        report.unconfirmed += 1
        report.unconfirmedKeys.push(result.target.key)
        break
    }
  }
  return report
}
