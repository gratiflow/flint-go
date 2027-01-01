import { expect, test } from '@playwright/test';

import { openLanguageMenu, openSettingsSections } from './settings-navigation.js';
import { fulfillModified, openPanelPage, visitWithResponse } from './support.js';

// Check the same pattern against the live code and persisted data so the
// temporary credential never needs to leave the page or appear in diagnostics.
async function expectTokenPrivacy(page, visible) {
  expect(await page.evaluate(() => {
    const token = /flint_[a-zA-Z0-9]{32,}/;
    return {
      revealed: token.test(document.querySelector('.flint-api-token-secret')?.textContent ?? ''),
      inDocument: token.test(document.documentElement.innerHTML),
      persisted: token.test(JSON.stringify([history.state, localStorage, sessionStorage, location.href])),
    };
  })).toEqual({ revealed: visible, inDocument: visible, persisted: false });
}

async function checkLogoutLabels(page, label, providerLabel) {
  const menu = page.locator('.flint-account');
  const trigger = menu.locator('summary');
  await trigger.press('Enter');
  const form = menu.locator('form[data-flint-exit]');
  await expect(form.getByRole('button')).toHaveCount(providerLabel ? 2 : 1);
  const first = form.getByRole('button', { name: label, exact: true });
  await first.focus();
  if (providerLabel) {
    const provider = form.getByRole('button', { name: providerLabel, exact: true });
    await expect(first).toHaveAttribute('name', 'mode');
    await expect(first).toHaveAttribute('value', 'local');
    await expect(provider).toHaveAttribute('name', 'mode');
    await expect(provider).toHaveAttribute('value', 'provider');
    await page.keyboard.press('Tab');
    await expect(provider).toBeFocused();
  } else {
    expect(await first.getAttribute('name')).toBeNull();
    expect(await first.getAttribute('value')).toBeNull();
  }
  await page.keyboard.press('Escape');
  await expect(trigger).toBeFocused();
}

async function checkHostSecurity(page, settings) {
  const path = '/admin/settings/security';
  const heading = 'Password and sessions';
  const link = settings.getByRole('link', { name: heading, exact: true });
  // Supply SSO menu flags on a password session. On one visit also supply
  // the partial result exercised by TestStarterHostSecurityPassword. The
  // next language reload comes from the real server after the flash is gone.
  async function visitSecurity(flags, revocationFailed = false) {
    await openSettingsSections(page);
    await expect(link).toHaveAttribute('href', path);
    await visitWithResponse(page, { path, link, heading, status: 200 }, async route => {
      const response = await route.fetch();
      expect(response.status()).toBe(200);
      const data = await response.json();
      expect(data.props.profile.logoutUrl).toBe('/logout');
      expect(data.props.profile.logoutChoice).toBeFalsy();
      expect(data.props.profile.logoutProvider).toBeUndefined();
      Object.assign(data.props.profile, flags);
      if (revocationFailed) {
        data.props.accountSecurityCompleted = 'change-password';
        data.props.accountSecurityMessages = {
          en: 'Password changed. Could not revoke your API tokens. Retry revocation in API tokens.',
          ru: 'Пароль изменён. Не удалось отозвать API-токены. Повторите отзыв в разделе «API-токены».',
        };
      }
      await fulfillModified(route, response, { json: data });
    });
  }
  await checkLogoutLabels(page, 'Sign out');
  await visitSecurity({ logoutProvider: true }, true);
  await checkLogoutLabels(page, 'Sign out at the SSO provider');
  await expect(page.locator('.security-message')).toContainText('Could not revoke your API tokens.');
  await openLanguageMenu(page);
  await page.getByRole('button', { name: 'Русский', exact: true }).press('Enter');
  await expect(page.locator('.security-message')).toContainText('Не удалось отозвать API-токены.');
  await expect(page.getByRole('link', { name: 'Управление моими API-токенами', exact: true }))
    .toHaveAttribute('href', '/admin/settings/api-tokens');
  await expect(page.locator('input[name=password]')).toHaveCount(0);
  await openLanguageMenu(page);
  await page.getByRole('button', { name: 'English', exact: true }).press('Enter');
  await expect(page.locator('.security-message')).toContainText('Could not revoke your API tokens.');
  await expect(page.locator('input[name=password]')).toHaveCount(0);
  await page.goBack();
  await expect(page.getByRole('heading', { name: 'API tokens', exact: true })).toBeVisible();
  await visitSecurity({ logoutChoice: true });
  await expect(page.locator('.security-message')).toHaveCount(0);
  await expect(page.getByRole('heading', { name: 'Active devices', exact: true })).toHaveCount(0);
  await expect(page.getByRole('link', { name: 'Back to settings', exact: true })).toHaveAttribute('href', '/admin/settings');
  await expectTokenPrivacy(page, false);
  await test.info().attach('password-and-sessions', {
    body: await page.screenshot({ animations: 'disabled', fullPage: true }), contentType: 'image/png',
  });
  await checkLogoutLabels(page, 'Sign out on this device', 'Sign out at the SSO provider');
  const sessions = page.getByRole('form', { name: 'Other devices', exact: true });
  const current = sessions.getByLabel('Current password', { exact: true });
  await current.focus();
  await page.keyboard.press('Tab');
  await expect(sessions.getByRole('button', { name: 'Sign out other devices' })).toBeFocused();
  const password = page.getByRole('form', { name: 'Change password', exact: true });
  await password.getByLabel('Confirm new password').focus();
  await page.keyboard.press('Tab');
  await expect(password.getByRole('button', { name: 'Change password', exact: true })).toBeFocused();
  await page.keyboard.press('Tab');
  await expect(password.getByRole('button', { name: 'Change password and revoke all my API tokens' })).toBeFocused();
  await openLanguageMenu(page);
  await page.getByRole('button', { name: 'Русский', exact: true }).press('Enter');
  await expect(page.getByRole('heading', { name: 'Пароль и сеансы' })).toBeVisible();
  await expect(page.getByRole('link', { name: 'Назад к настройкам', exact: true })).toHaveAttribute('href', '/admin/settings');
  await expect(page.getByRole('button', { name: 'Выйти на других устройствах' })).toBeVisible();
  await expect(page.getByRole('button', { name: 'Сменить пароль и отозвать все мои API-токены' })).toBeVisible();
  await checkLogoutLabels(page, 'Выйти на этом устройстве', 'Выйти у провайдера SSO');
  await openLanguageMenu(page);
  await page.getByRole('button', { name: 'English', exact: true }).press('Enter');
  await expect(current).toBeVisible();
  await current.fill('invalid-browser-password');
  await current.press('Enter');
  await expect(page.locator('.security-message[role="status"]')).toHaveText('The current password is incorrect.');
  await expect(current).toHaveValue('');
  await openLanguageMenu(page);
  await page.getByRole('button', { name: 'Русский', exact: true }).press('Enter');
  await expect(page.locator('.security-message[role="status"]')).toHaveText('Текущий пароль указан неверно.');
  await openLanguageMenu(page);
  await page.getByRole('button', { name: 'English', exact: true }).press('Enter');
  await expect(page.locator('.security-message[role="status"]')).toHaveText('The current password is incorrect.');
  expect(await page.evaluate(() => JSON.stringify([document.documentElement.innerHTML, history.state,
    localStorage, sessionStorage, location.href]).includes('invalid-browser-password'))).toBe(false);
  await expectTokenPrivacy(page, false);
}

test('personal and admin API tokens work end-to-end across React and Vue', async ({ page, request }) => {
  // 1. Self-service Settings -> API tokens: verify default lifetime is 30 days,
  //    selecting 7 days persists when toggling scopes (Vue regression check),
  //    one-time plaintext banner works and clears on Close, and Bearer /api/me succeeds.
  await openPanelPage(page, '/admin/settings/api-tokens');
  await expect(page.getByRole('heading', { name: 'API tokens', exact: true })).toBeVisible();

  const create = page.getByRole('button', { name: 'Create token', exact: true });
  const secretCode = page.locator('.flint-api-token-secret');
  async function issue(name) {
    await create.press('Enter');
    await expect(page.getByLabel('Token name', { exact: true })).toBeFocused();
    await page.getByLabel('Token name', { exact: true }).fill(name);
    const expiration = page.getByLabel('Expiration', { exact: true });
    await expect(expiration).toHaveValue('30');
    await expect(expiration.locator('option[value="0"]')).toHaveCount(0);
    await expect(page.getByRole('checkbox', { name: /Full access/ })).toHaveCount(0);
    await expiration.selectOption('7');
    await page.getByRole('checkbox', { name: /Read profile/ }).check();
    await expect(expiration).toHaveValue('7');
    await page.getByLabel('Current password', { exact: true }).fill('local-flint-demo');
    await page.getByRole('form', { name: 'Create API token' }).getByRole('button', { name: 'Create token', exact: true }).click();
    await expect(secretCode).toBeVisible();
    await expectTokenPrivacy(page, true);
  }

  await issue('Browser E2E Token');
  const copy = page.getByRole('button', { name: 'Copy token', exact: true });
  await expect(copy).toBeFocused();
  await page.keyboard.press('Escape');
  await expect(secretCode).toBeVisible();
  await page.evaluate(() => { Object.defineProperty(navigator, 'clipboard', { configurable: true, value: undefined }); });
  await copy.click();
  await expect(page.getByRole('alert')).toContainText('Select and copy the token manually.');
  expect(await secretCode.evaluate(el => getComputedStyle(el).userSelect === 'all' &&
    !JSON.stringify([history.state, localStorage, sessionStorage, location.href]).includes(el.textContent))).toBe(true);
  const plaintext = (await secretCode.innerText()).trim();
  expect(plaintext.startsWith('flint_')).toBe(true);

  await page.getByRole('button', { name: 'Close', exact: true }).click();
  await expect(secretCode).toHaveCount(0);
  await expect(create).toBeVisible();
  await expect(create).toBeFocused();
  await expectTokenPrivacy(page, false);

  // Leave the second reveal open and exercise history restoration before
  // fetching a fresh list, since issuance does not change Inertia page props.
  const temporary = 'Browser navigation token';
  await issue(temporary);
  const settings = page.getByRole('navigation', { name: 'Settings', exact: true });
  await openSettingsSections(page);
  await settings.getByRole('link', { name: 'Interface', exact: true }).click();
  await expect(page).toHaveURL(/\/admin\/settings\/interface$/);
  await expect(settings.locator('a[aria-current=page]')).toHaveText('Interface');
  await expect(secretCode).toHaveCount(0);
  await expectTokenPrivacy(page, false);
  await page.goBack();
  await expect(page).toHaveURL(/\/admin\/settings\/api-tokens$/);
  await expect(page.getByRole('heading', { name: 'API tokens', exact: true })).toBeVisible();
  await expect(secretCode).toHaveCount(0);
  await expectTokenPrivacy(page, false);
  await page.goForward();
  await expect(page).toHaveURL(/\/admin\/settings\/interface$/);
  await expectTokenPrivacy(page, false);
  await page.goBack();
  await expect(page).toHaveURL(/\/admin\/settings\/api-tokens$/);
  await expectTokenPrivacy(page, false);
  await page.reload();
  const temporaryRow = page.locator('.flint-api-token-item', { hasText: temporary });
  await temporaryRow.getByRole('button', { name: `Revoke ${temporary}`, exact: true }).click();
  await page.getByRole('dialog').getByRole('button', { name: 'Revoke', exact: true }).click();
  await expect(temporaryRow).toHaveCount(0);

  await page.getByRole('button', { name: 'Revoke all', exact: true }).click();
  await expect(page.getByLabel('Current password', { exact: true })).toBeFocused();
  await page.getByRole('button', { name: 'Cancel', exact: true }).click();
  const personalRow = page.locator('.flint-api-token-item', { hasText: 'Browser E2E Token' });
  await expect(personalRow).toBeVisible();
  await expect(personalRow).toContainText('Active token');
  await expect(personalRow).not.toContainText('Never expires');

  const meOK = await request.get('/api/me', {
    headers: { Authorization: `Bearer ${plaintext}` },
  });
  expect(meOK.status()).toBe(200);

  await test.step('host security forms and SSO menu choices are keyboard accessible in both languages',
    () => checkHostSecurity(page, settings));

  // 2. Admin management: search by owner email, Reset clears filter inputs in both React and Vue,
  //    and revoking immediately invalidates the Bearer token.
  await page.goto('/admin/settings/user-api-tokens');
  await expect(page.getByRole('heading', { name: 'User API tokens', exact: true })).toBeVisible();

  await expect(page.getByRole('link', { name: 'Personal settings → API tokens', exact: true })).toHaveAttribute('href', '/admin/settings/api-tokens');
  const searchInput = page.getByLabel('Search', { exact: true });
  await searchInput.fill('admin@example.test');
  await page.getByRole('button', { name: 'Apply', exact: true }).click();
  await expect(page).toHaveURL(/q=admin%40example\.test/);
  await expect(page.locator('.flint-api-token-item', { hasText: 'Browser E2E Token' })).toBeVisible();

  await page.getByRole('link', { name: 'Reset', exact: true }).click();
  await expect(page).toHaveURL(/\/admin\/settings\/user-api-tokens$/);
  await expect(searchInput).toHaveValue('');

  const adminRow = page.locator('.flint-api-token-item', { hasText: 'Browser E2E Token' });
  await adminRow.getByRole('button', { name: 'Revoke Browser E2E Token' }).click();
  await page.getByRole('dialog').getByRole('button', { name: 'Revoke', exact: true }).click();
  await expect(page.locator('.flint-api-token-item', { hasText: 'Browser E2E Token' })).toHaveCount(0);

  const meRevoked = await request.get('/api/me', {
    headers: { Authorization: `Bearer ${plaintext}` },
  });
  expect(meRevoked.status()).toBe(401);
});
