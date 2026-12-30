interface UploadConflict {
  response?: { status?: number; data?: { code?: string; exists?: boolean } }
}

export function isFileExistsConflict(error: unknown): boolean {
  const response = (error as UploadConflict | null)?.response
  return response?.status === 409 && (response.data?.code === 'file_exists' || response.data?.exists === true)
}
