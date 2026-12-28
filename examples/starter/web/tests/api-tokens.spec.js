import { expect, test } from '@playwright/test';

import { signIn } from './support.js';

test('personal and admin API tokens work end-to-end across React and Vue', async ({ page, request }) => {
  await signIn(page);

  // 1. Self-service Settings -> API tokens: verify default lifetime is 30 days,
  //    selecting 7 days persists when toggling scopes (Vue regression check),
  //    one-time plaintext banner works and clears on Close, and Bearer /api/me succeeds.
  await page.goto('/admin/settings/api-tokens');
  await expect(page.getByRole('heading', { name: 'API tokens', exact: true })).toBeVisible();

  await page.getByRole('button', { name: 'Create token', exact: true }).click();
  await expect(page.getByLabel('Token name', { exact: true })).toBeFocused();
  await page.getByLabel('Token name', { exact: true }).fill('Browser E2E Token');
  const expiration = page.getByLabel('Expiration', { exact: true });
  await expect(expiration).toHaveValue('30');
  await expiration.selectOption('7');
  await page.getByRole('checkbox', { name: /Read profile/ }).check();
  await expect(expiration).toHaveValue('7');
  await page.getByLabel('Current password', { exact: true }).fill('local-flint-demo');
  await page.getByRole('form', { name: 'Create API token' }).getByRole('button', { name: 'Create token', exact: true }).click();

  const secretCode = page.locator('.flint-api-token-secret');
  await expect(secretCode).toBeVisible();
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
