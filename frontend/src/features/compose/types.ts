export interface ComposeProject {
  name: string
  status: 'running' | 'partial' | 'stopped' | 'unknown'
  containers?: ComposeContainer[]
}

export interface ComposeContainer {
  id: string
  name: string
  service: string
  state: string
  status: string
  ports: string
}
