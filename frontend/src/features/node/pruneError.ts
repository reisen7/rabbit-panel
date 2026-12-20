import { isAxiosError } from 'axios'
import { useI18n } from '@/composables/useI18n'
import { toast } from '@/composables/useToast'
import { getErrorMessage, handleUnauthorized } from '@/utils/request'

// A null worker name means the request pruned the local Docker daemon.
export function reportPruneError(error: unknown, workerName: string | null): void {
  const { t } = useI18n()
  const response = isAxiosError(error) ? error.response : undefined
  if (response?.status === 401) {
    handleUnauthorized()
    return
  }

  const message = getErrorMessage(response?.data)
  if (response?.status === 404 && !message) {
    toast.error(workerName === null
      ? t('node.pruneMasterUnsupported')
      : t('node.pruneUnsupported', { node: workerName }))
    return
  }

  const detail = message || (response ? `HTTP ${response.status}` : t('node.pruneUnknownError'))
  toast.error(workerName === null
    ? t('node.pruneMasterFailed', { error: detail })
    : t('node.pruneFailed', { node: workerName, error: detail }))
}
