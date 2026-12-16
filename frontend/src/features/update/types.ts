export interface SystemUpdateInfo {
  current_version: string
  current_commit: string
  current_build_time: string
  latest_version: string
  has_update: boolean
  deploy_mode: 'docker' | 'binary' | string
  image: string
  image_tag: string
  can_update: boolean
  ignored_version: string
  ignored: boolean
  release_url: string
  release_notes: string
  message: string
  last_check_time: string
  last_update_time: string
  last_update_status: string
  last_update_error: string
}

export interface UpdateTaskStatus {
  status: string
  stage: string
  progress: number
  progress_known: boolean
  last_update_time: string
  last_error: string
  log_lines: string[]
}
