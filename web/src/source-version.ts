export const sourceRepository = 'https://github.com/hop9527/ny123'

export function isSourceVersion(version: string) {
  return /^[0-9a-f]{40}$/.test(version)
}

export function shortVersion(version: string) {
  return isSourceVersion(version) ? version.slice(0, 12) : version
}

export type UpdateInfo = {
  current_version: string
  latest: { version: string; url: string }
  update_available: boolean
}
