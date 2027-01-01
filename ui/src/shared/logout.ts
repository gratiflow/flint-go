import type { Profile } from './contracts.ts'

export function logoutActions(profile: Pick<Profile, 'logoutChoice' | 'logoutProvider'>) {
  const provider = 'Sign out at the SSO provider'
  if (profile.logoutChoice) return [
    { label: 'Sign out on this device', mode: 'local' },
    { label: provider, mode: 'provider' },
  ]
  return [{ label: profile.logoutProvider ? provider : 'Sign out', mode: undefined }]
}
