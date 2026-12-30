import { expect, test } from '@playwright/test';
import { field, signInDirectory } from './support.js';

// Minimal valid 1x1 PNG buffer.
const TINY_PNG = Buffer.from(
  'iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR42mNk+M9QDwADhgGAWjR9awAAAABJRU5ErkJggg==',
  'base64',
);

test.describe('P3.2 Ordered Media Gallery', () => {
  test('uploads, reorders, sets cover, saves, removes, and enforces independent resource bounds', async ({ page }) => {
    await signInDirectory(page);

    // 1. Product gallery with cover selection & reordering.
    await page.goto('/panel/gallery-products/1/edit');
    const editor = page.locator('[data-gallery-editor="gallery"]');
    await expect(editor).toBeVisible();
    const cards = editor.locator('.flint-gallery-card');
    await expect(cards).toHaveCount(2);
    await expect(cards.nth(0)).toContainText('hero.png');
    await expect(cards.nth(0)).toHaveAttribute('data-cover', 'true');
    await expect(cards.nth(1)).toContainText('side.png');

    // Stage a new PNG without committing yet -> labeled "Uploaded, unsaved".
    await editor.locator('input[type="file"]').setInputFiles({
      name: 'detail.png',
      mimeType: 'image/png',
      buffer: TINY_PNG,
    });
    await expect(cards).toHaveCount(3);
    await expect(cards.nth(2)).toContainText('detail.png');
    await expect(cards.nth(2)).toContainText('Uploaded, unsaved');

    const home = page.getByRole('navigation', { name: 'Administration' }).getByRole('link', { name: 'Home', exact: true });
    const prompt = page.getByRole('dialog', { name: 'Save changes before leaving?' });
    await home.click();
    await prompt.getByRole('button', { name: 'Stay', exact: true }).click();
    await expect(cards.nth(2)).toHaveAttribute('data-status', 'staged');

    // The form and its gallery cannot be saved as one transaction.
    const name = field(page, 'Name');
    const original = await name.inputValue();
    await name.fill('Another draft');
    await home.click();
    const discard = page.getByRole('dialog', { name: 'Discard unsaved changes?' });
    await expect(discard).toBeVisible();
    await expect(page.getByRole('dialog')).toHaveCount(1);
    await expect(discard.getByRole('button', { name: 'Save and leave' })).toHaveCount(0);
    await discard.getByRole('button', { name: 'Cancel' }).click();
    await expect(name).toHaveValue('Another draft');
    await name.fill(original);

    // A rejected gallery write keeps the staged receipt and focuses the problem.
    await page.route('**/panel/gallery-products/1/gallery/gallery', route => route.fulfill({
      status: 422, json: { message: 'Choose a different cover.' },
    }), { times: 1 });
    await home.click();
    await prompt.getByRole('button', { name: 'Save and leave' }).click();
    await expect(editor.getByText('Choose a different cover.')).toBeFocused();
    await expect(cards.nth(2)).toHaveAttribute('data-status', 'staged');

    // Move side.png (id=2) earlier, and promote side.png to cover.
    await editor.locator('[data-gallery-earlier="2"]').click();
    await expect(cards.nth(0)).toContainText('side.png');
    await editor.locator('[data-gallery-cover="2"]').click();
    await expect(cards.nth(0)).toHaveAttribute('data-cover', 'true');

    // A confirmed exit saves all three changes and resumes only the original link.
    const writes = [];
    const visits = [];
    page.on('request', request => {
      const path = new URL(request.url()).pathname;
      if (request.method() === 'PATCH') writes.push(path);
      if (request.method() === 'GET' && request.headers()['x-inertia']) visits.push(path);
    });
    await home.click();
    await prompt.getByRole('button', { name: 'Save and leave' }).click();
    await expect(page).toHaveURL(/\/panel$/);
    expect(writes).toEqual(['/panel/gallery-products/1/gallery/gallery']);
    expect(visits).toEqual(['/panel']);
    await page.goto('/panel/gallery-products/1/edit');
    await expect(cards).toHaveCount(3);
    await expect(cards.nth(0)).toContainText('side.png');
    await expect(cards.nth(0)).toHaveAttribute('data-cover', 'true');
    await expect(cards.nth(2)).toContainText('detail.png');
    await expect(cards.nth(2)).toHaveAttribute('data-status', 'saved');

    // Mark hero.png (id=1) for removal and save the gallery.
    await editor.locator('[data-gallery-remove="1"]').click();
    await editor.locator('[data-gallery-save="gallery"]').click();

    await expect(cards).toHaveCount(2);
    await expect(cards.nth(0)).toContainText('side.png');
    await expect(cards.nth(0)).toHaveAttribute('data-cover', 'true');
    await expect(cards.nth(1)).toContainText('detail.png');

    // Reload from server to verify order, cover, and removal persisted.
    await page.reload();
    const reloadedCards = page.locator('[data-gallery-editor="gallery"] .flint-gallery-card');
    await expect(reloadedCards).toHaveCount(2);
    await expect(reloadedCards.nth(0)).toContainText('side.png');
    await expect(reloadedCards.nth(0)).toHaveAttribute('data-cover', 'true');
    await expect(reloadedCards.nth(1)).toContainText('detail.png');

    // A native parent save cannot carry gallery edits made while its PATCH is in flight.
    const pending = Promise.withResolvers();
    await page.route('**/panel/gallery-products/1', async route => {
      await pending.promise;
      await route.continue();
    }, { times: 1 });
    await name.fill('Updated product');
    const saving = page.waitForRequest(request => request.method() === 'PATCH' &&
      new URL(request.url()).pathname === '/panel/gallery-products/1');
    await page.getByRole('button', { name: 'Save', exact: true }).click();
    await saving;
    try {
      await expect(editor.locator('[data-gallery-add]')).toBeDisabled();
      await expect(editor.locator('[data-gallery-earlier]').last()).toBeDisabled();
      await expect(editor.locator('[data-gallery-remove]').first()).toBeDisabled();
      await expect(reloadedCards.first()).toHaveAttribute('draggable', 'false');
      await reloadedCards.first().dispatchEvent('dragstart');
      await reloadedCards.last().dispatchEvent('drop');
      await expect(reloadedCards.first()).toContainText('side.png');
      await expect(editor.getByRole('button', { name: 'Discard changes' })).toHaveCount(0);
    } finally {
      pending.resolve();
    }
    await expect(page).toHaveURL(/\/panel\/gallery-products(?:\?.*)?$/);
    await expect(page.getByText('Updated product', { exact: true }).first()).toBeVisible();

    // 2. Independent second model (gallery-articles): no cover column & MaxItems=2.
    await page.goto('/panel/gallery-articles/1/edit');
    const articleEditor = page.locator('[data-gallery-editor="assets"]');
    await expect(articleEditor).toBeVisible();
    await expect(articleEditor.locator('.flint-gallery-card')).toHaveCount(1);
    await expect(articleEditor.locator('[data-gallery-cover]')).toHaveCount(0);

    await articleEditor.locator('input[type="file"]').setInputFiles({
      name: 'diagram.png',
      mimeType: 'image/png',
      buffer: TINY_PNG,
    });
    await expect(articleEditor.locator('.flint-gallery-card')).toHaveCount(2);
    // Dropzone disappears once MaxItems (2) is reached.
    await expect(articleEditor.locator('.flint-gallery-dropzone')).toHaveCount(0);
    await articleEditor.locator('[data-gallery-save="assets"]').click();
    await expect(articleEditor.locator('.flint-gallery-card')).toHaveCount(2);
    await expect(articleEditor.locator('[data-status="saved"]')).toHaveCount(2);
  });
});
