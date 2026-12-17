// Match the POSIX paths used by SFTP and the server's path.Join for child entries.
export function resolveDirectoryPath(current: string, input: string): string {
  const parts = input.startsWith('/') ? [] : current.split('/').filter(Boolean)
  for (const segment of input.split('/')) {
    if (!segment || segment === '.') continue
    if (segment === '..') parts.pop()
    else parts.push(segment)
  }
  return '/' + parts.join('/')
}
