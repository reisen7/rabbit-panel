const shortCommitLength = 12

export function formatShortCommit(commit?: string): string {
  const normalized = commit?.trim()
  if (!normalized) return '-'
  return normalized.length > shortCommitLength ? normalized.slice(0, shortCommitLength) : normalized
}
