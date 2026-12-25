// Same rule Compose.vue applies when creating a project from the UI.
export const COMPOSE_PROJECT_NAME_RE = /^[a-zA-Z0-9_-]+$/

export function validateComposeProjectName(raw: string): 'required' | 'invalid' | null {
  const name = raw.trim()
  if (!name) return 'required'
  if (!COMPOSE_PROJECT_NAME_RE.test(name)) return 'invalid'
  return null
}

export function suggestComposeProjectName(containerName: string): string {
  const suggestion = containerName
    .replace(/^\/+/, '')
    .replace(/[^a-zA-Z0-9_-]+/g, '-')
    .replace(/^-+|-+$/g, '')
  return suggestion || 'container-export'
}
