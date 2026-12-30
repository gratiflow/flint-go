import { expect, test } from '@playwright/test';
import { signInDirectory } from './support.js';

const staffPath = '/panel/staff';

test('delegated staff profiles: sections, typed fields, validation, CAS edit, and denied cross-department target', async ({ page }) => {
  await page.setViewportSize({ width: 1280, height: 860 });
  await signInDirectory(page);
  await page.goto(staffPath);

  // Only Engineering staff are visible (Clara Ruiz from Finance is hidden).
  await expect(page.locator('[data-staff-row="emp-1"]')).toBeVisible();
  await expect(page.locator('[data-staff-row="emp-2"]')).toBeVisible();
  await expect(page.locator('[data-staff-row="emp-3"]')).toHaveCount(0);
  await expect(page.locator('[data-staff-row="emp-1"]')).toContainText('Remote');
  await expect(page.locator('[data-staff-row="emp-1"]')).toContainText('Yes');

  // Owner has administrator directory permission -> Administrators link is visible.
  await expect(page.locator('[data-staff-admin-link]')).toBeVisible();

  // Open Alice Chen drawer and verify both ProfileSection fieldsets render.
  await page.locator('[data-staff-open="emp-1"]').click();
  await expect(page.locator('[data-staff-form]')).toBeVisible();
  await expect(page.locator('[data-profile-section="contact"]')).toBeVisible();
  await expect(page.locator('[data-profile-section="schedule"]')).toBeVisible();

  const extInput = page.locator('#staff-field-extension');
  await extInput.fill('1234567890');
  await page.keyboard.press('Escape');
  const discard = page.getByRole('dialog', { name: 'Save changes before leaving?' });
  await discard.getByRole('button', { name: 'Stay', exact: true }).click();
  await expect(extInput).toHaveValue('1234567890');

  // 422 validation error focuses invalid field.
  const badResp = page.waitForResponse(r => r.url().endsWith('/staff/emp-1') && r.request().method() === 'PATCH');
  await page.keyboard.press('Escape');
  await discard.getByRole('button', { name: 'Save and leave' }).click();
  expect((await badResp).status()).toBe(422);
  await expect(extInput).toBeFocused();

  // Valid CAS update across all 5 typed kinds: text, select, boolean (false), date (cleared -> null), textarea ("").
  await extInput.fill('404');
  await page.locator('#staff-field-job_title').fill('Staff Engineer');
  await page.locator('#staff-field-work_mode').selectOption('hybrid');
  await page.locator('#staff-field-on_call').uncheck();
  await page.locator('#staff-field-start_date').fill('');
  await page.locator('#staff-field-notes').fill('');
  const okResp = page.waitForResponse(r => r.url().endsWith('/staff/emp-1') && r.request().method() === 'PATCH');
  await page.locator('[data-staff-save]').click();
  const patchReply = await okResp;
  expect(patchReply.status()).toBe(200);
  const sentBody = patchReply.request().postDataJSON();
  expect(sentBody.values.on_call).toBe(false);
  expect(sentBody.values.start_date).toBeNull();
  expect(sentBody.values.notes).toBe('');

  await expect(page.locator('[data-staff-row="emp-1"]')).toContainText('Staff Engineer');
  await expect(page.locator('[data-staff-row="emp-1"]')).toContainText('404');
  await expect(page.locator('[data-staff-row="emp-1"]')).toContainText('Hybrid');
  await expect(page.locator('[data-staff-row="emp-1"]')).toContainText('No');

  // Direct PATCH against out-of-scope Finance employee emp-3 or reserved field email is rejected with 403.
  const csrf = await page.locator('meta[name="csrf-token"]').getAttribute('content');
  const crossDept = await page.request.patch('/panel/staff/emp-3', {
    headers: { Accept: 'application/json', 'X-CSRF-TOKEN': csrf },
    data: { expectedVersion: '1', values: { job_title: 'Injected' } },
  });
  expect(crossDept.status()).toBe(403);
  const reservedField = await page.request.patch('/panel/staff/emp-1', {
    headers: { Accept: 'application/json', 'X-CSRF-TOKEN': csrf },
    data: { expectedVersion: '2', values: { email: 'evil@example.test' } },
  });
  expect(reservedField.status()).toBe(403);

  // A concurrent edit can also narrow field access. Save and leave must
  // stop, remove the revoked field and keep only the permitted local edits.
  const patches = [];
  await page.route('**/panel/staff/emp-1', async route => {
    if (route.request().method() !== 'PATCH') return route.continue();
    patches.push(route.request().postDataJSON());
    if (patches.length > 1) return route.fulfill({ status: 403, json: { message: 'Access denied.' } });
    await route.fulfill({ status: 409, json: {
      code: 'record_changed',
      current: { id: 'emp-1', name: 'Alice Chen', version: '3', values: { job_title: 'Lead', notes: 'Team B' } },
      readable: ['job_title', 'notes'], editable: ['job_title', 'notes'], saveUrl: '/panel/staff/emp-1',
    } });
  });
  await extInput.fill('505');
  await page.locator('#staff-field-job_title').fill('Principal');
  await page.keyboard.press('Escape');
  await discard.getByRole('button', { name: 'Save and leave' }).click();
  const keep = page.locator('[data-staff-conflict-keep]');
  await expect(keep).toBeVisible();
  await expect(extInput).toHaveCount(0);
  await expect(page.locator('#staff-field-notes')).toHaveValue('Team B');
  await expect(page.locator('[data-staff-save]')).toBeDisabled();
  await keep.click();
  await expect(page.locator('#staff-field-job_title')).toHaveValue('Principal');
  expect(patches).toHaveLength(1);
  await page.locator('[data-staff-save]').click();
  await expect(page.locator('[data-staff-form]')).toHaveCount(0);
  expect(patches).toEqual([
    { expectedVersion: '2', values: { extension: '505', job_title: 'Principal' } },
    { expectedVersion: '3', values: { job_title: 'Principal' } },
  ]);
});
