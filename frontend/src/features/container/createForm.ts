import type { ContainerCreateForm } from './createStore'
import type { CreateContainerRequest } from './types'

type ValidationError = 'imageRequired' | 'invalidCreatePort' | 'incompleteCreateMount'
type CreateFormResult = { payload: CreateContainerRequest } | { error: ValidationError }

function isValidPort(value: string): boolean {
  return /^\d+$/.test(value) && Number(value) >= 1 && Number(value) <= 65535
}

function isValidContainerPort(value: string): boolean {
  const match = /^(\d+)(?:\/(?:tcp|udp|sctp))?$/.exec(value)
  return !!match && isValidPort(match[1]!)
}

function nonEmptyMappings(rows: ContainerCreateForm['ports']) {
  return rows.map(({ host, container }) => ({ host: host.trim(), container: container.trim() }))
    .filter(({ host, container }) => host || container)
}

export function prepareContainerCreate(form: ContainerCreateForm): CreateFormResult {
  const image = form.image.trim()
  if (!image) return { error: 'imageRequired' }

  const ports = nonEmptyMappings(form.ports)
  if (ports.some(({ host, container }) => !isValidPort(host) || !isValidContainerPort(container))) {
    return { error: 'invalidCreatePort' }
  }

  const volumes = form.volumes
    .map(({ host, container, readOnly }) => ({
      host: host.trim(),
      container: container.trim(),
      ...(readOnly ? { readOnly: true } : {}),
    }))
    .filter(({ host, container }) => host || container)
  if (volumes.some(({ host, container }) => !host || !container)) {
    return { error: 'incompleteCreateMount' }
  }

  return {
    payload: {
      image,
      name: form.name.trim(),
      restart: form.restart,
      network: form.network.trim(),
      ports,
      volumes,
      env: form.envs.filter(env => env.key),
    },
  }
}
