export interface RegistryInfo {
  id: string
  name: string
  url: string
  username?: string
  isDefault: boolean
  createdAt: string
}

export interface CreateRegistryRequest {
  name: string
  url: string
  username?: string
  password?: string
}

export interface RegistryTestResult {
  success: boolean
  message: string
  latency?: number
}
