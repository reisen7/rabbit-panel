export interface ImageInfo {
  id: string
  name: string
  tag: string
  size: string
  created: string
  in_use: boolean
  used_by: string[]
  used_by_count: number
}
