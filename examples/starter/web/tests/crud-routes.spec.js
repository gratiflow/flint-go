import { expect, test } from '@playwright/test';
import { directoryOwnerSession, isFormSubmission } from './support.js';

test.beforeEach(directoryOwnerSession());

test('a custom Show link takes precedence over drawer clicks without local details', async ({ page }) => {
  await page.goto('/panel/demo-stores?sort=id');
  const row = page.getByRole('row').filter({ hasText: 'Riverside' });
  const id = await row.locator('[data-grid-column="id"]').innerText();
  const target = '/panel/my-tasks/' + id.trim() + '/show?sort=id';
  await expect(row.getByRole('link', { name: 'View', exact: true })).toHaveAttribute('href', target);
  await expect(row).toHaveAttribute('data-clickable', 'true');
  await row.locator('[data-grid-column="id"]').click();
  await expect(page).toHaveURL(target);
  await expect(page.getByText('Custom store page', { exact: true })).toBeVisible();
});

test('custom CRUD paths preserve validation, inline edits and conflict recovery', async ({ page }) => {
  const stores = '/panel/demo-stores';
  const input = page => page.getByRole('textbox', { name: 'Store', exact: true });
  const button = (page, name) => page.getByRole('button', { name, exact: true });
  await page.goto(stores);
  const create = page.getByRole('link', { name: 'New record', exact: true });
  await expect(create).toHaveAttribute('href', '/panel/my-tasks/new');
  await create.click();
  await expect(page).toHaveURL('/panel/my-tasks/new');
  await input(page).fill('Route fixture');
  await input(page).press('Enter');
  await expect(page).toHaveURL(stores);
  const edit = page.getByRole('row').filter({ hasText: 'Route fixture' }).getByRole('link', { name: 'Edit', exact: true });
  const editURL = await edit.getAttribute('href');
  expect(editURL).toMatch(/^\/panel\/demo-stores\/\d+\/edit$/);
  const saveURL = '/panel/my-tasks/' + editURL.split('/').at(-2) + '/save';
  async function submit(tab, control) {
    const [response] = await Promise.all([
      tab.waitForResponse(r => new URL(r.url()).pathname === saveURL && isFormSubmission(r.request(), 'POST')),
      control.click(),
    ]);
    return response;
  }

  await edit.click();
  await input(page).fill('Riverside');
  await submit(page, button(page, 'Save'));
  await expect(input(page)).toHaveAccessibleDescription(/A store with this name already exists/);
  await expect(page).toHaveURL(editURL);
  await expect(input(page)).toHaveValue('Riverside');
  await input(page).fill('Form draft');

  const other = await page.context().newPage();
  await other.goto(stores);
  await button(other, 'Route fixture').click();
  await input(other).fill('Hilltop');
  expect((await submit(other, button(other, 'Save'))).status()).toBe(422);
  await expect(other.getByRole('alert').filter({ hasText: 'A store with this name already exists.' })).toBeVisible();
  await expect(input(other)).toHaveValue('Hilltop');
  await input(other).fill('Inline update');
  expect((await submit(other, button(other, 'Save'))).status()).toBe(200);
  await expect(button(other, 'Inline update')).toBeVisible();
  await other.close();

  const stale = await submit(page, button(page, 'Save'));
  await expect(page.getByRole('heading', { name: 'Record changed' })).toBeVisible();
  await expect(page).toHaveURL(editURL);
  await expect(input(page)).toHaveValue('Form draft');
  const retry = await submit(page, button(page, 'Apply my changes'));
  expect(retry.request().postDataJSON().revision).not.toBe(stale.request().postDataJSON().revision);
  await expect(page).toHaveURL(stores);
  await expect(button(page, 'Form draft')).toBeVisible();
});
