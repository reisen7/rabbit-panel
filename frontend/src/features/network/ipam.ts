import type { NetworkInfo } from './types'

export function formatNetworkIpam({ subnet, gateway, ipam }: Pick<NetworkInfo, 'subnet' | 'gateway' | 'ipam'>): string {
  if (subnet && gateway) return `${subnet} (${gateway})`
  return subnet || gateway || ipam || '-'
}
