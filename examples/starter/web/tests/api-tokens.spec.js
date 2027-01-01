import { expect, test } from '@playwright/test';

import { openSettingsSections } from './settings-navigation.js';
import { openPanelPage } from './support.js';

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

test('personal and admin API tokens work end-to-end across React and Vue', async ({ page, request }) => {
  // 1. Self-service Settings -> API tokens: verify default lifetime is 30 days,
  //    selecting 7 days persists when toggling scopes (Vue regression check),
  //    one-time plaintext banner works and clears on Close, and Bearer /api/me succeeds.
  await openPanelPage(page, '/admin/settings/api-tokens');
  await expect(page.getByRole('heading', { name: 'API tokens', exact: true })).toBeVisible();

  const create = page.getByRole('button', { name: 'Create token', exact: true });
  const secretCode = page.locator('.flint-api-token-secret');
  async function issue(name) {
    await create.click();
    await expect(page.getByLabel('Token name', { exact: true })).toBeFocused();
    await page.getByLabel('Token name', { exact: true }).fill(name);
    const expiration = page.getByLabel('Expiration', { exact: true });
    await expect(expiration).toHaveValue('30');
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
  expect(plaintext).toMatch(/^flint_/);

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
