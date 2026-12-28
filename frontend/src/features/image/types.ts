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

export interface ImageLayer {
  id: string
  created: number
  createdBy: string
  size: number
  comment: string
  emptyLayer: boolean
}

export interface ImageDetail {
  id: string
  repoTags: string[]
  repoDigests: string[]
  created: string
  size: number
  architecture: string
  os: string
  author: string
  dockerVersion: string
  comment: string
  workingDir: string
  user: string
  entrypoint: string[]
  cmd: string[]
  exposedPorts: string[]
  volumes: string[]
  env: string[]
  labels: Record<string, string>
  layers: ImageLayer[]
}
