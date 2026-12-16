// File Types
export interface FileInfo {
  name: string
  path: string
  size: number
  mode: string
  mod_time: string
  is_dir: boolean
  is_link?: boolean
}

// Theme and Language Types
export type Theme = 'light' | 'dark'
export type Language = 'zh-CN' | 'en-US'

// API Response Types
export interface ApiResponse<T> {
  data?: T
  error?: string
  status: number
}
