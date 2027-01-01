import assert from 'node:assert/strict'
import test from 'node:test'
import { ensureLocale, translate } from '../src/shared/locale.ts'
import { logoutActions } from '../src/shared/logout.ts'

test('the account menu names the actual logout and submits a mode only when there is a choice', async () => {
  await ensureLocale('ru')
  const actions = (profile: Parameters<typeof logoutActions>[0]) =>
    logoutActions(profile).map(({ label, mode }) => [mode, translate('en', label), translate('ru', label)])
  assert.deepEqual(actions({}), [[undefined, 'Sign out', 'Выйти']])
  assert.deepEqual(actions({ logoutProvider: true }), [
    [undefined, 'Sign out at the SSO provider', 'Выйти у провайдера SSO'],
  ])
  assert.deepEqual(actions({ logoutChoice: true }), [
    ['local', 'Sign out on this device', 'Выйти на этом устройстве'],
    ['provider', 'Sign out at the SSO provider', 'Выйти у провайдера SSO'],
  ])
})
