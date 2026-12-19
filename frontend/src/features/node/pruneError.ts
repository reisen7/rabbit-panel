import { isAxiosError } from 'axios'
import { useI18n } from '@/composables/useI18n'
import { toast } from '@/composables/useToast'
import { getErrorMessage, handleUnauthorized } from '@/utils/request'

export function reportPruneError(error: unknown, node: string): void {
  const { t } = useI18n()
  const response = isAxiosError(error) ? error.response : undefined
  if (response?.status === 401) {
    handleUnauthorized()
    return
  }

  const message = getErrorMessage(response?.data)
  if (response?.status === 404 && !message) {
    toast.error(t('node.pruneUnsupported', { node }))
    return
  }

  const detail = message || (response ? `HTTP ${response.status}` : t('node.pruneUnknownError'))
  toast.error(t('node.pruneFailed', {
    node,
    error: detail,
  }))
}
