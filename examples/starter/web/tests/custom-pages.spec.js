import { readFile } from 'node:fs/promises';
import { expect, test } from '@playwright/test';

import { fulfillModified, signIn } from './support.js';

const panel = '/office';
const analytics = panel + '/analytics';
const reviews = panel + '/reviews';
const bell = page => page.getByRole('button', { name: 'Notifications', exact: true });
const menu = page => page.getByRole('navigation', { name: 'Administration' });
const reviewLink = page => menu(page).getByRole('link', { name: 'Reviews', exact: true });
const reviewStatus = page => page.getByRole('combobox', { name: 'Review status', exact: true });
const preview = row => row.getByRole('button', { name: /^Preview · / });

async function approvalStatus(page, id) {
  const token = await page.locator('meta[name="csrf-token"]').getAttribute('content');
  return (await page.request.post(reviews + '/' + id + '/approve', {
    headers: { Accept: 'application/json', 'X-CSRF-TOKEN': token }, data: {},
  })).status();
}

// Exercise the actual dialog, native download, tab order and document scroll.
async function previewOnPhone(page, table, first) {
  const viewport = page.viewportSize();
  await page.setViewportSize({ width: 320, height: 300 });
  const url = reviews + '?source=moderation';
  await page.goto(url);
  const { props } = JSON.parse(await page.locator('script[data-page]').first().textContent());
  expect(props.data.map(item => item.url)).toEqual([reviews + '/1', reviews + '/2']);
  expect(JSON.stringify(props.data)).not.toMatch(/Sam Lee|@samlee|Private team|Day pass|teamId|\/reviews\/3\//);
  expect(props.data[1]).not.toHaveProperty('fileUrl');
  const filter = reviewStatus(page);
  await filter.selectOption('published');
  await expect(page.getByText('No reviews with this status.')).toBeVisible();
  await filter.selectOption('pending');
  await expect(table.getByRole('row')).toHaveCount(3);
  expect(await page.evaluate(() => document.documentElement.scrollWidth)).toBeLessThanOrEqual(320);
  expect(await table.evaluate(el => el.scrollWidth <= el.parentElement.clientWidth)).toBe(true);

  const trigger = preview(first);
  await trigger.focus();
  await trigger.evaluate(el => el.scrollIntoView({ block: 'center' }));
  const scroll = await page.evaluate(() => window.scrollY);
  expect(scroll).toBeGreaterThan(0);
  await page.keyboard.press('Enter');
  const drawer = page.getByRole('dialog', { name: 'A quiet workspace' });
  await expect(drawer.getByRole('button', { name: 'Close', exact: true })).toBeFocused();
  await expect(drawer.getByRole('tabpanel', { name: 'Review' })).toHaveText('Light, spacious, and quiet even at lunchtime.');
  await expect(drawer.getByRole('button', { name: 'Approve' })).toBeEnabled();
  await expect(page).toHaveURL(url);
  await page.keyboard.press('Tab');
  await expect(drawer.getByRole('tab', { name: 'Review' })).toBeFocused();
  await page.keyboard.press('ArrowRight');
  await expect(drawer.getByRole('tab', { name: 'Author', selected: true })).toBeFocused();
  await expect(drawer.getByRole('tabpanel', { name: 'Author' })).toHaveText('Alex Rivera · @alexrivera');
  await page.keyboard.press('ArrowRight');
  await expect(drawer.getByRole('tab', { name: 'Files', selected: true })).toBeFocused();
  const file = drawer.getByRole('link', { name: 'Download visit pass' });
  await expect(file).toHaveAttribute('href', reviews + '/1/file');
  expect(await drawer.evaluate(el => el.scrollWidth <= el.clientWidth && el.getBoundingClientRect().right <= innerWidth)).toBe(true);
  expect(await drawer.getByRole('tablist').evaluate(el => el.scrollWidth <= el.clientWidth)).toBe(true);
  await page.keyboard.press('Tab');
  await expect(file).toBeFocused();
  const downloading = page.waitForEvent('download');
  await page.keyboard.press('Enter');
  const download = await downloading;
  expect(download.suggestedFilename()).toBe('visit-pass.txt');
  expect(await readFile(await download.path(), 'utf8')).toBe('Day pass for desk 14, 11:30–14:00.\n');
  await page.keyboard.press('Escape');
  await expect(drawer).toBeHidden();
  await expect(trigger).toBeFocused();
  await expect(page).toHaveURL(url);
  await expect(filter).toHaveValue('pending');
  expect(await page.evaluate(() => window.scrollY)).toBe(scroll);
  await filter.selectOption('all');
  await page.setViewportSize(viewport);
}

if (process.env.FLINT_TEST_CUSTOM_PAGES === '1') {
  test('the unmodified SDK scaffold discovers custom pages without CRUD', async ({ page }) => {
    await page.goto(analytics);
    await expect(page).toHaveURL(/\/login$/);
    await signIn(page);
    await page.getByRole('link', { name: 'Open Flint admin' }).click();
    await expect(page).toHaveURL(panel);
    await menu(page).getByRole('link', { name: 'Analytics' }).click();
    await expect(page).toHaveURL(analytics);
    await expect(page.locator('.flint-layout')).toHaveCount(1);
    await expect(page.getByRole('heading', { name: 'Analytics' })).toBeVisible();
    await expect(page.getByText('Visits to the public site, grouped by day and source.')).toBeVisible();
    await expect(page.locator('.report-total')).toHaveText('630');
    const chart = page.getByRole('radiogroup', { name: 'Daily visits' });
    const bars = chart.getByRole('radio');
    await expect(bars).toHaveCount(7);
    await expect(bars.first()).toHaveAccessibleName('7 days ago · 71 visits');
    await bars.first().press('ArrowRight');
    await expect(bars.nth(1)).toBeChecked();
    await expect(page.locator('.report-day')).toHaveText('6 days ago · 95 visits');
    const reload = page.getByRole('button', { name: 'Refresh report' });
    await reload.focus();
    await expect(page.getByRole('tooltip', { name: 'Reload the selected period' })).toBeVisible();
    await reload.press('Escape');
    await expect(page.getByRole('tooltip', { name: 'Reload the selected period' })).toBeHidden();
    await expect(page.getByRole('listitem').filter({ hasText: 'Search' })).toContainText('340');
    const refresh = page.waitForResponse(analytics + '/metrics?period=fortnight');
    await page.getByLabel('Period').selectOption('fortnight');
    expect((await refresh).ok()).toBe(true);
    await expect(page.locator('.report-total')).toHaveText('994');
    await expect(bars).toHaveCount(14);
    await expect(bars.first()).toHaveAccessibleName('14 days ago · 42 visits');
    await expect(bars.first()).toBeChecked();
    await page.setViewportSize({ width: 320, height: 740 });
    const reloadSize = await reload.boundingBox();
    expect(Math.min(reloadSize.width, reloadSize.height)).toBeGreaterThanOrEqual(44);
    await bars.last().check();
    await expect(page.locator('.report-day')).toHaveText('Yesterday · 90 visits');
    expect(await bars.evaluateAll(items => items.every(item => item.offsetWidth >= 44))).toBe(true);
    expect(await chart.evaluate(element => element.scrollLeft)).toBeGreaterThan(0);
    expect(await page.evaluate(() => document.documentElement.scrollWidth)).toBeLessThanOrEqual(320);
    await expect(page.getByRole('listitem').filter({ hasText: 'Search' })).toContainText('536');
    await expect(page).toHaveURL(analytics);
    await page.route('**/analytics/metrics?period=fortnight', route => route.fulfill({ status: 503, json: {} }), { times: 1 });
    await reload.click();
    await expect(page.getByRole('alert')).toContainText('Could not refresh visits');
    await expect(bars.last()).toBeChecked();
    await reload.click();
    await expect(page.getByRole('alert')).toHaveCount(0);
    await expect(reload).toBeEnabled();
    await page.route('**/analytics/metrics?period=week', route => route.fulfill({
      json: { period: 'week', total: 0, daily: [], peak: 0, sources: [] },
    }), { times: 1 });
    await page.getByLabel('Period').selectOption('week');
    await expect(page.getByText('No visits for this period.')).toBeVisible();
    await expect(page.getByText('No traffic sources.')).toBeVisible();
    expect((await page.request.get(analytics + '/metrics?period=bad')).status()).toBe(422);
    expect((await page.request.get(panel + '/categories')).status()).toBe(404);
    expect((await page.request.get('/admin/analytics')).status()).toBe(404);
  });

  test('custom indicators share refreshes with the built-in notification and operation controls', async ({ page }) => {
    await signIn(page);
    const calls = { inbox: 0, jobs: 0 };
    let stale = false;
    await page.route(url => url.pathname === panel + '/notifications/summary', async route => {
      calls.inbox++;
      const response = await route.fetch();
      expect(response.status()).toBe(200);
      await fulfillModified(route, response, { json: { unread: calls.inbox + 3 } });
    });
    await page.route(panel + '/operations?list=1', async route => {
      calls.jobs++;
      const headers = route.request().headers();
      expect(headers['x-flint-operation-scope']).toBeTruthy();
      if (stale) headers['x-flint-operation-scope'] = 'stale';
      const response = await route.fetch({ headers });
      const data = await response.json();
      if (stale) {
        expect(response.status()).toBe(403);
        expect(data.code).toBe('operation_scope_changed');
        return route.fulfill({ response });
      }
      expect(response.status()).toBe(200);
      expect(data.scope).toBe(headers['x-flint-operation-scope']);
      await fulfillModified(route, response, { json: { ...data, unread: 2 } });
    });
    await page.goto(analytics);
    const inbox = page.getByRole('link', { name: /^Inbox ·/ });
    const jobs = page.getByRole('link', { name: /^Jobs ·/ });
    const stock = page.getByRole('link', { name: 'My operations', exact: true });
    await expect(inbox).toHaveAttribute('href', panel + '/notifications');
    await expect(jobs).toHaveAttribute('href', panel + '/operations');
    await expect(stock).toBeVisible();
    await expect(bell(page)).toBeVisible();
    const refresh = () => page.evaluate(() => document.dispatchEvent(new Event('visibilitychange')));
    await refresh();
    await expect(inbox).toHaveText('Inbox · 4 unread');
    await expect(bell(page)).toHaveAttribute('aria-description', 'Unread notifications · 4');
    await expect(jobs).toHaveText('Jobs · 0 active · 2 unread');
    await expect(stock.locator('strong')).toHaveText('2');
    expect(calls).toEqual({ inbox: 1, jobs: 1 });

    stale = true;
    await refresh();
    await expect(inbox).toHaveText('Inbox · 5 unread');
    await expect(jobs).toHaveCount(0);
    await expect(stock).toHaveCount(0);
    // A fresh Inertia page must not revive the rejected scope.
    await reviewLink(page).click();
    await expect(page.getByRole('table', { name: 'Review queue' })).toBeVisible();
    await menu(page).getByRole('link', { name: 'Analytics' }).click();
    await expect(inbox).toBeVisible();
    await refresh();
    await expect(inbox).toHaveText('Inbox · 6 unread');
    await expect(jobs).toHaveCount(0);
    await expect(stock).toHaveCount(0);
    expect(calls).toEqual({ inbox: 3, jobs: 2 });
    await page.reload();
    await expect(jobs).toHaveText('Jobs · 0 active · 0 unread');
    await expect(stock).toBeVisible();
  });

  test('custom moderation, badges, personal history and direct access', async ({ page, browser, baseURL }) => {
    await signIn(page);
    const posts = [];
    const approvals = () => posts.filter(path => path.startsWith(reviews + '/'));
    page.on('request', request => {
      if (request.method() === 'POST') posts.push(new URL(request.url()).pathname);
    });
    await page.goto(reviews + '/1');
    await expect(page.getByText('Alex Rivera · Pending')).toBeVisible();
    expect(await page.locator('script[data-page]').first().textContent()).not.toContain('/approve');
    expect(posts).toEqual([]);
    await page.goto(analytics);
    await expect(reviewLink(page)).toHaveAttribute('aria-description', '2');
    await reviewLink(page).click();
    const table = page.getByRole('table', { name: 'Review queue' });
    await expect(table.getByRole('row')).toHaveCount(3);
    await expect(table).not.toContainText('Private team review');
    const first = table.getByRole('row').filter({ hasText: 'A quiet workspace' });
    await first.getByRole('link').click();
    await expect(page).toHaveURL(reviews + '/1');
    await expect(page.locator('.flint-layout')).toHaveCount(1);
    await expect(page.getByRole('navigation', { name: 'Breadcrumbs' })).toContainText('Review details');
    await expect(reviewLink(page)).toHaveAttribute('aria-current', 'page');
    await expect(page.getByText('Alex Rivera · Pending')).toBeVisible();
    const note = page.getByRole('textbox', { name: 'Moderator note' });
    await note.fill('Check the author before publishing');
    await page.evaluate(() => history.back());
    const discard = page.getByRole('dialog', { name: 'Discard unsaved changes?' });
    await discard.getByRole('button', { name: 'Cancel' }).click();
    await expect(discard).toBeHidden();
    await expect(page).toHaveURL(reviews + '/1');
    await expect(note).toHaveValue('Check the author before publishing');
    await note.clear();
    await page.getByRole('link', { name: 'Back to reviews' }).click();
    await expect(page).toHaveURL(reviews);
    await previewOnPhone(page, table, first);
    expect(posts).toEqual([]);
    expect((await page.request.get(reviews + '/3')).status()).toBe(404);
    expect((await page.request.get(reviews + '/3/file')).status()).toBe(404);
    expect((await page.request.get(reviews + '/2/file')).status()).toBe(404);
    expect(await approvalStatus(page, 3)).toBe(404);
    await first.getByRole('button', { name: 'Approve' }).click();
    await expect(first).toContainText('Published');
    expect(approvals()).toEqual([reviews + '/1/approve']);
    await expect(page.locator('.flint-notification')).toContainText('Review approved.');
    await expect(reviewLink(page)).toHaveAttribute('aria-description', '1');
    await expect(bell(page).locator('strong')).toHaveText('1');
    await expect(bell(page)).toHaveAttribute('aria-description', 'Unread notifications · 1');
    await page.emulateMedia({ forcedColors: 'active' });
    await expect(bell(page).locator('strong')).toHaveCSS('border-top-style', 'solid');
    await expect(bell(page).locator('strong')).toBeVisible();
    await page.emulateMedia({ forcedColors: 'none' });
    expect(await approvalStatus(page, 1)).toBe(409);
    await bell(page).click();
    await expect(page.locator('.flint-inbox-heading strong')).toHaveText('Notifications Unread 1');
    const notice = 'Published · A quiet workspace';
    await page.getByRole('link', { name: notice }).click();
    await expect(page).toHaveURL(reviews + '/1');
    await expect(page.getByText('Alex Rivera · Published')).toBeVisible();
    await expect(bell(page).locator('strong')).toHaveText('1');

    const editor = await browser.newPage({ baseURL });
    try {
      await signIn(editor, 'editor@example.test');
      await editor.goto(analytics);
      await expect(editor.getByRole('heading', { name: 'Analytics' })).toBeVisible();
      await expect(reviewLink(editor)).toHaveCount(0);
      expect((await editor.request.get(reviews)).status()).toBe(403);
      expect((await editor.request.get(reviews + '/1')).status()).toBe(403);
      expect((await editor.request.get(reviews + '/1/file')).status()).toBe(403);
      expect(await approvalStatus(editor, 2)).toBe(403);
      await bell(editor).click();
      await expect(editor.getByText('No notifications yet.')).toBeVisible();
    } finally {
      await editor.close();
    }

    // A fresh browser session for the same owner sees the original notice.
    const owner = await browser.newPage({ baseURL });
    try {
      await signIn(owner);
      await owner.goto(analytics);
      await bell(owner).click();
      await owner.getByRole('link', { name: 'All notifications' }).click();
      await expect(owner).toHaveURL(panel + '/notifications');
      const history = owner.getByRole('main');
      await expect(history.getByRole('link', { name: notice })).toBeVisible();
      await expect(history.locator('.flint-inbox-list li')).toHaveCount(1);
      const filter = history.getByRole('button', { name: 'Unread', exact: true });
      await filter.click();
      await expect(filter).toHaveAttribute('aria-pressed', 'true');

      // The second delivery arrives after the owner's history was loaded.
      // Marking all on that page must leave the newer notice unread.
      await page.getByRole('link', { name: 'Back to reviews' }).click();
      const second = table.getByRole('row').filter({ hasText: 'Great coffee' });
      const status = reviewStatus(page);
      const beforePreview = posts.length;
      await status.selectOption('published');
      await expect(second).toHaveCount(0);
      await preview(first).press('Enter');
      const published = page.getByRole('dialog', { name: 'A quiet workspace' });
      await expect(published.getByText('Published', { exact: true })).toBeVisible();
      await expect(published.getByRole('button', { name: 'Approve' })).toHaveCount(0);
      await page.keyboard.press('Escape');
      await expect(preview(first)).toBeFocused();
      await status.selectOption('pending');
      await expect(first).toHaveCount(0);
      await preview(second).press('Enter');
      const pending = page.getByRole('dialog', { name: 'Great coffee' });
      await expect(pending.getByRole('tabpanel')).toHaveText('The single origin espresso was my favorite.');
      await pending.getByRole('tab', { name: 'Review' }).press('End');
      await expect(pending.getByRole('tabpanel', { name: 'Files' })).toHaveText('No attachments.');
      await expect(pending.getByRole('link')).toHaveCount(0);
      expect(posts).toHaveLength(beforePreview);
      expect(approvals()).toEqual([reviews + '/1/approve']);
      await pending.getByRole('button', { name: 'Approve' }).press('Enter');
      await expect(pending).toBeHidden();
      await expect(status).toBeFocused();
      await expect(status).toHaveValue('pending');
      await expect(page).toHaveURL(reviews);
      await expect(page.getByText('No reviews with this status.')).toBeVisible();
      await status.selectOption('all');
      await expect(second).toContainText('Published');
      expect(approvals()).toEqual([reviews + '/1/approve', reviews + '/2/approve']);
      await history.getByRole('button', { name: 'Mark all as read' }).click();
      await expect(history.getByRole('link', { name: 'Published · Great coffee' })).toBeVisible();
      await expect(history.getByRole('link', { name: notice })).toHaveCount(0);
      await expect(bell(owner).locator('strong')).toHaveText('1');
      await history.getByRole('button', { name: 'Mark as read' }).click();
      await expect(history.getByText('No unread notifications.')).toBeVisible();
      await expect(bell(owner).locator('strong')).toHaveCount(0);
      await owner.reload();
      await expect(history.getByRole('link', { name: notice })).toBeVisible();
      await expect(history.locator('.flint-inbox-list li')).toHaveCount(2);
      await expect(history.getByRole('button', { name: 'Mark as read' })).toHaveCount(0);
    } finally {
      await owner.close();
    }
  });
}
