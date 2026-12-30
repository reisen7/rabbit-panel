import { computed, onBeforeUnmount, ref } from 'vue'
import { isFileExistsConflict } from '@/shared/fileUpload'
import { useConfirm } from './useConfirm'
import { useI18n } from './useI18n'
import { useToast } from './useToast'

const MAX_UPLOAD_BYTES = 10 * 1024 * 1024

interface UploadTarget {
  label: string
  path: string
  upload: (name: string, base64: string, overwrite: boolean) => Promise<void>
}

function readBase64(file: File): Promise<string> {
  return new Promise((resolve, reject) => {
    const reader = new FileReader()
    reader.onload = () => resolve((reader.result as string).split(',')[1] || '')
    reader.onerror = () => reject(reader.error)
    reader.readAsDataURL(file)
  })
}

export function useFileUpload(
  getTarget: () => UploadTarget | null,
  refresh: () => Promise<void>,
  reportError?: (error: unknown) => Promise<void>,
) {
  const { t } = useI18n()
  const toast = useToast()
  const { confirm } = useConfirm()
  const uploading = ref(false)
  // Each context change produces a new snapshot, even when switching back to the same path.
  const currentTarget = computed(getTarget)
  let pickedTarget: UploadTarget | null = null
  let disposed = false
  onBeforeUnmount(() => { disposed = true })

  function triggerUpload(picker?: { open: () => void }) {
    if (uploading.value) return
    pickedTarget = currentTarget.value
    if (pickedTarget) picker?.open()
  }

  async function handleFileSelect(file: File) {
    const target = pickedTarget
    pickedTarget = null
    if (!target || uploading.value) return
    const isCurrent = () => !disposed && target === currentTarget.value
    if (!isCurrent()) return
    if (file.size > MAX_UPLOAD_BYTES) {
      toast.error(t('file.fileTooLarge'))
      return
    }

    uploading.value = true
    try {
      const content = await readBase64(file)
      if (!isCurrent()) return
      try {
        await target.upload(file.name, content, false)
      } catch (error) {
        if (!isFileExistsConflict(error)) throw error
        if (!isCurrent()) return
        const confirmed = await confirm({
          title: t('file.overwriteTitle'),
          description: t('file.confirmOverwrite', { target: target.label, path: target.path, name: file.name }),
          confirmText: t('file.overwrite'),
          destructive: true,
        })
        if (!confirmed || !isCurrent()) return
        await target.upload(file.name, content, true)
      }
      if (!isCurrent()) return
      toast.success(t('file.uploadSuccess'))
      await refresh()
    } catch (error) {
      // The request interceptor reports HTTP failures; SFTP also handles host key changes.
      if (isCurrent()) await reportError?.(error)
    } finally {
      uploading.value = false
    }
  }

  return { uploading, triggerUpload, handleFileSelect }
}
