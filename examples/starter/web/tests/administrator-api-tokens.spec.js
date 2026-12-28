import { expect, test } from '@playwright/test';
import { signInDirectory as signIn } from './support.js';

const base = '/panel';

// Run on a fresh server. The directory scenarios already consume all eight
// login attempts per minute from the same IP, including the failed password.
test('independent administrators issue a catalog token and revoke it in project settings', async ({ page }) => {
  await signIn(page);
  await page.goto(base + '/settings/user-api-tokens');
  const toolbar = page.locator('.flint-api-tokens__toolbar');
  await toolbar.getByRole('link', { name: 'Administrator API tokens', exact: true }).click();
  await expect(page.getByRole('heading', { name: 'Administrator API tokens', exact: true })).toBeVisible();
  await page.locator('.flint-locale summary').click();
  await page.getByRole('button', { name: 'Русский', exact: true }).click();
  await expect(page.getByRole('heading', { name: 'API-токены администраторов', exact: true })).toBeVisible();
  await page.locator('.flint-locale summary').click();
  await page.getByRole('button', { name: 'English', exact: true }).click();
  await toolbar.getByRole('link', { name: 'Personal settings → API tokens', exact: true }).click();
  await page.getByRole('button', { name: 'Create token', exact: true }).click();
  const form = page.getByRole('form', { name: 'Create API token' });
  await form.getByLabel('Token name', { exact: true }).fill('Directory reader');
  await form.getByRole('checkbox', { name: /Read catalog/ }).check();
  await form.getByLabel('Current password', { exact: true }).fill('directory-fixture-password');
  await form.getByRole('button', { name: 'Create token', exact: true }).click();
  const secret = page.locator('.flint-api-token-secret');
  await expect(secret).toBeVisible();
  const token = (await secret.innerText()).trim();
  const headers = { Authorization: 'Bearer ' + token, Accept: 'application/json' };
  expect((await page.request.get('/api/catalog/sellers', { headers })).status()).toBe(200);
  expect((await page.request.get('/api/me', { headers })).status()).toBe(401);
  expect(await page.evaluate(value => JSON.stringify(history.state).includes(value), token)).toBe(false);
  await page.getByRole('button', { name: 'Close', exact: true }).click();
  await expect(secret).toHaveCount(0);
  await page.goto(base + '/settings/admin-api-tokens');
  const row = page.locator('.flint-api-token-item', { hasText: 'Directory reader' });
  await row.getByRole('button', { name: 'Revoke Directory reader' }).click();
  await page.getByRole('dialog').getByRole('button', { name: 'Revoke', exact: true }).click();
  await expect(row).toHaveCount(0);
  expect((await page.request.get('/api/catalog/sellers', { headers })).status()).toBe(401);
});
