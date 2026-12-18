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

export interface ImagePrunePreview {
  danglingCount: number
  unusedTaggedImages: string[]
}

export interface ImagePruneRequest {
  includeUnused: boolean
}

export interface ImagePruneResult {
  imagesDeleted: string[]
  spaceReclaimed: number
}
