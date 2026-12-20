import { expect, it } from 'vitest'
import { formatNetworkIpam } from '@/features/network/ipam'

it('displays Docker subnet and gateway ahead of legacy IPAM', () => {
  expect(formatNetworkIpam({ subnet: '172.18.0.0/16', gateway: '172.18.0.1', ipam: 'legacy' })).toBe('172.18.0.0/16 (172.18.0.1)')
  expect(formatNetworkIpam({ subnet: '172.18.0.0/16' })).toBe('172.18.0.0/16')
  expect(formatNetworkIpam({ gateway: '172.18.0.1' })).toBe('172.18.0.1')
  expect(formatNetworkIpam({ ipam: 'legacy' })).toBe('legacy')
  expect(formatNetworkIpam({})).toBe('-')
})
