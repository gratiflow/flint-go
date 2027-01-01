import { readFile } from 'node:fs/promises';
import { fileURLToPath } from 'node:url';
import { expect, test } from '@playwright/test';
import { directoryOwnerSession, signInDirectory } from './support.js';

test.beforeEach(directoryOwnerSession());

const tickets = '/panel/ticket-desk';
const orders = '/panel/order-desk';
const bulkMove = '/panel/tickets/bulk-actions/move';

function button(scope, name) {
  return scope.getByRole('button', { name, exact: true });
}

function row(page, id) {
  return page.locator('tbody tr').filter({ has: page.getByText('#' + id, { exact: true }) });
}

function shouldCapture(info, client) {
  return process.env.FLINT_TEST_ACTION_SCREENSHOTS === '1' && info.project.name === 'custom-' + client;
}

async function capture(page, info, client) {
  await expect(page.locator('html')).toHaveAttribute('lang', 'en');
  const path = fileURLToPath(new URL('../../docs/starter-actions-' + client + '.png', import.meta.url));
  await page.mouse.move(1, 1);
  await page.screenshot({ path, animations: 'disabled' });
  await info.attach('action-' + client, { path, contentType: 'image/png' });
}

async function readRows(page, desk = tickets, query = '') {
  const response = await page.request.get(desk + '/rows' + query);
  expect(response.status()).toBe(200);
  return response.json();
}

async function submit(dialog, name, path, status) {
  const result = dialog.page().waitForResponse(response => response.url().endsWith(path));
  await button(dialog, name).click();
  const response = await result;
  expect(response.status(), path).toBe(status);
  return response.request().postDataJSON();
}

test('reviews three of five tickets, reconciles a conflict and confirms only the remaining two', async ({ page }, info) => {
  await page.setViewportSize({ width: 1350, height: 870 });
  await page.goto(tickets);
  const history = button(row(page, 1), 'History');
  await history.press('Enter');
  const drawer = page.getByRole('dialog', { name: 'History' });
  const timeline = drawer.getByRole('region', { name: 'History' });
  await expect(timeline).toContainText('worker/router');
  await expect(timeline.locator('ins')).toHaveText('inbox');
  await button(timeline, 'Load more').press('Enter');
  await expect(timeline).toContainText('customer/7');
  await expect(timeline).not.toContainText('Original message');
  await expect(button(timeline, 'Preview restoration')).toHaveCount(0);
  await drawer.getByRole('combobox', { name: 'Ticket' }).selectOption('3');
  await expect(timeline).toContainText('customer/19');
  await expect(timeline.getByRole('listitem')).toHaveCount(1);
  await page.keyboard.press('Escape');
  await expect(history).toBeFocused();
  await expect(button(row(page, 2), 'History')).toHaveCount(0);
  const filter = page.getByRole('combobox', { name: 'Queue', exact: true });
  const sort = page.getByRole('combobox', { name: 'Sort', exact: true });
  await filter.selectOption('inbox');
  await sort.selectOption('desc');
  await button(page, 'Apply').click();
  await page.getByRole('link', { name: 'Next', exact: true }).click();
  await expect(page).toHaveURL(/ticket-desk\?filter=inbox&sort=desc&page=2$/);
  await expect(page.locator('tbody th span')).toHaveText(['#5', '#4', '#3', '#2', '#1']);
  const all = page.getByRole('checkbox', { name: 'Select all on this page' });
  await all.check();
  const name = 'Move 3 of 5';
  await button(page, name).click();
  const dialog = page.getByRole('dialog', { name: 'Move selected tickets?' });
  for (const id of [4, 3, 1]) await expect(dialog.getByText('#' + id, { exact: true })).toBeVisible();
  await dialog.getByText('Skipped 2').click();
  await expect(dialog.getByText('Closed tickets cannot be moved.', { exact: false })).toHaveCount(2);
  const queue = dialog.getByLabel('Queue');
  await queue.selectOption('billing');
  if (shouldCapture(info, 'react')) await capture(page, info, 'react');

  // A second operator moves #4 out of the inbox, leaving the original confirmation stale.
  const token = await page.locator('meta[name="csrf-token"]').getAttribute('content');
  const concurrent = await page.request.post('/panel/tickets/4/actions/move', {
    headers: { Accept: 'application/json', 'X-CSRF-TOKEN': token },
    data: { revision: '1', values: { queue: 'support' }, confirmed: true },
  });
  expect(concurrent.status()).toBe(200);
  const writes = [];
  page.on('request', request => {
    if (request.url().endsWith(bulkMove)) writes.push(request.postDataJSON());
  });
  const previous = await submit(dialog, name, bulkMove, 409);
  expect(previous.records.map(record => record.id).sort()).toEqual(['1', '3', '4']);
  await expect(dialog.getByRole('alert')).toContainText('The selection changed.');
  await expect(dialog).toContainText('Available now: 2');
  await expect(queue).toHaveValue('billing');
  await expect(dialog.getByText('#4', { exact: true })).toHaveCount(0);
  const before = await readRows(page);
  expect(before.rows.map(item => item.state)).toEqual(['inbox', 'inbox', 'inbox', 'support', 'inbox']);
  expect(writes).toHaveLength(1);
  const current = await submit(dialog, /^Move 2/, bulkMove, 200);
  expect(current.records.map(record => record.id).sort()).toEqual(['1', '3']);
  expect(current.values.queue).toBe('billing');
  await expect(dialog).toHaveCount(0);
  await expect(all).toBeFocused();
  await expect(all).not.toBeChecked();
  await expect(page).toHaveURL(/ticket-desk\?filter=inbox&sort=desc&page=2$/);
  await expect(filter).toHaveValue('inbox');
  await expect(sort).toHaveValue('desc');
  await expect(page.locator('tbody th span')).toHaveText(['#5', '#2']);
  const after = await readRows(page);
  expect(after.rows.map(item => item.state)).toEqual(['billing', 'inbox', 'billing', 'support', 'inbox']);
  expect(writes).toHaveLength(2);
});

test('retries only the table read when a single move succeeded and refresh failed', async ({ page }) => {
  await page.goto(tickets + '?sort=desc');
  const path = '/panel/tickets/10/actions/move';
  let writes = 0;
  page.on('request', request => { if (request.url().endsWith(path)) writes++; });
  await button(row(page, 10), 'Move').click();
  const dialog = page.getByRole('dialog', { name: 'Move selected tickets?' });
  await dialog.getByLabel('Queue').selectOption('support');
  await page.route(url => url.pathname === tickets + '/rows', route => route.fulfill({ status: 503 }), { times: 1 });
  await submit(dialog, 'Move', path, 200);
  await button(page, 'Refresh list').click();
  await expect(row(page, 10)).toContainText('Support');
  expect(writes).toBe(1);
});

test('checks an uncertain result before moving exactly three of five tickets', async ({ page }) => {
  await page.goto(tickets + '?sort=desc');
  const all = page.getByRole('checkbox', { name: 'Select all on this page' });
  await all.check();
  const move = button(page, 'Move 3 of 5');
  const dialog = page.getByRole('dialog', { name: 'Move selected tickets?' });
  await button(row(page, 8), 'Move').click();
  await dialog.getByLabel('Queue').selectOption('billing');
  await page.route('**/tickets/8/actions/move', route => route.abort(), { times: 1 });
  await button(dialog, 'Move').click();
  await expect(move).toBeDisabled();
  await button(row(page, 8), 'Refresh list').click();
  await expect(move).toBeEnabled();
  await expect(row(page, 8)).toContainText('Inbox');

  await page.setViewportSize({ width: 1250, height: 420 });
  await page.evaluate(() => window.scrollTo(0, 80));
  await expect.poll(() => page.evaluate(() => window.scrollY)).toBe(80);
  const writes = [];
  page.on('request', request => {
    if (request.url().endsWith(bulkMove)) writes.push(request.postDataJSON());
  });
  await move.click();
  await dialog.getByLabel('Queue').selectOption('billing');
  const result = page.waitForResponse(response => response.url().endsWith(bulkMove));
  await button(dialog, 'Move 3 of 5').evaluate(element => { element.click(); element.click(); });
  expect((await result).status()).toBe(200);
  await expect(dialog).toHaveCount(0);
  await expect(all).toBeFocused();
  expect(await page.evaluate(() => window.scrollY)).toBe(80);
  expect(writes).toHaveLength(1);
  expect(writes[0].records.map(record => record.id)).toEqual(['10', '8', '6']);
  const after = await page.request.get(tickets + '/rows?sort=desc');
  expect((await after.json()).rows.map(item => item.state)).toEqual(['billing', 'inbox', 'billing', 'inbox', 'billing']);
});

test('validates the original cancellation form in Russian on a phone', async ({ page }, info) => {
  await page.goto(orders);
  if (shouldCapture(info, 'vue')) {
    await page.setViewportSize({ width: 390, height: 844 });
    await button(row(page, 1), 'Cancel order').click();
    const preview = page.getByRole('dialog', { name: 'Cancel selected orders?' });
    await preview.getByLabel('Reason').selectOption('other');
    await preview.getByLabel('Comment').fill('The customer rescheduled delivery.');
    await capture(page, info, 'vue');
    await page.keyboard.press('Escape');
    await expect(preview).toHaveCount(0);
    await page.setViewportSize({ width: 1350, height: 870 });
  }
  await page.locator('.flint-locale summary').click();
  await button(page, 'Русский').click();
  await expect(page.locator('html')).toHaveAttribute('lang', 'ru');
  await page.setViewportSize({ width: 390, height: 844 });
  const action = 'Отменить заказ';
  const path = '/panel/demo-orders/1/actions/cancel';
  await button(row(page, 1), action).click();
  const dialog = page.getByRole('dialog', { name: 'Отменить выбранные заказы?' });
  await expect(dialog.getByText('#1', { exact: true })).toBeVisible();
  const reason = dialog.getByLabel('Причина');
  const comment = dialog.getByLabel('Комментарий');
  await reason.selectOption('stock');
  await expect(comment).toHaveCount(0);
  await reason.selectOption('other');
  await expect(comment).toHaveAttribute('aria-required', 'true');
  await submit(dialog, action, path, 422);
  await expect(comment).toHaveAttribute('aria-invalid', 'true');
  await expect(comment).toBeFocused();
  await expect(reason).toHaveValue('other');
  await comment.fill('Покупатель перенёс доставку.');
  await expect.poll(() => dialog.evaluate(element => element.scrollWidth - element.clientWidth)).toBe(0);
  const payload = await submit(dialog, action, path, 200);
  expect(payload.values).toMatchObject({ reason: 'other', comment: 'Покупатель перенёс доставку.' });
  await expect(row(page, 1)).toContainText('Отменён');
  await expect(button(row(page, 1), action)).toBeDisabled();
  expect(await page.evaluate(() => document.documentElement.scrollWidth)).toBeLessThanOrEqual(390);
  expect((await readRows(page, orders)).rows[0].state).toBe('cancelled');
  await button(row(page, 1), 'История').click();
  const timeline = page.getByRole('dialog', { name: 'История' }).getByRole('region', { name: 'История' });
  await expect(timeline).toContainText('Запись изменена · cancel');
  await expect(timeline).toContainText('Отменён');
  await page.keyboard.press('Escape');
  await page.setViewportSize({ width: 1350, height: 870 });
  await page.locator('.flint-locale summary').click();
  await button(page, 'English').click();
  await expect(page.locator('html')).toHaveAttribute('lang', 'en');
});

test('revokes a live operator grant before confirmation and prevents a second submission', async ({ page, browser }) => {
  test.setTimeout(60_000);
  const deliveries = '/panel/deliveries?filter.state=failed';
  const reconciliation = '/panel/reconciliation?filter.state=unconfirmed';
  const attention = viewer => viewer.getByRole('region', { name: 'Needs attention', exact: true });
  await page.goto('/panel');
  await expect(attention(page).getByRole('listitem')).toHaveText([
    'Failed deliveriesCritical · 2 · oldest 34 min', 'Unconfirmed operationsCheck · 1 · oldest 12 min',
  ]);
  await expect(attention(page).locator('[data-tone="danger"]')).toHaveText('Failed deliveries');
  await expect(attention(page).locator('[data-tone="warning"]')).toHaveText('Unconfirmed operations');
  const pending = attention(page).getByRole('link', { name: 'Unconfirmed operations' });
  await expect(pending).toHaveAttribute('href', reconciliation);
  await pending.click();
  await expect(page).toHaveURL(reconciliation);
  await expect(page.getByText('Transfer 24', { exact: true })).toBeVisible();
  await expect(page.getByText('Transfer 25', { exact: true })).toHaveCount(0);
  await page.goto('/panel/access');
  await button(page, 'Create role').click();
  await page.getByLabel('Role ID').fill('support');
  await page.getByLabel('Role name').fill('Ticket operator');
  const grant = permission => page.getByRole('checkbox', { name: permission });
  await grant('resource.tickets.list').check();
  await grant('resource.deliveries.list').check();
  await grant('resource.tickets.update').check();
  await grant('tickets.move').check();
  await grant('tickets.archive').check();
  await button(page, 'Save').click();
  await expect(page.getByText('Ticket operator').first()).toBeVisible();
  await page.getByRole('tab', { name: 'Members' }).click();
  await page.getByLabel('Member namespace', { exact: true }).fill('flint-admin');
  await page.getByLabel('Member subject', { exact: true }).fill('2');
  await button(page, 'Add member').click();
  await expect(page.getByRole('region', { name: 'Members' }).getByText('flint-admin/2')).toBeVisible();
  await page.getByRole('tab', { name: 'Assignments' }).click();
  await page.getByLabel('Member', { exact: true }).selectOption({ label: 'flint-admin/2' });
  await page.getByLabel('Role', { exact: true }).selectOption('support');
  await page.getByLabel('Scope', { exact: true }).selectOption('panel');
  await button(page, 'Assign role').click();
  await expect(page.getByRole('region', { name: 'Assigned roles' }).getByText('Ticket operator · Entire panel')).toBeVisible();

  const context = await browser.newContext({ baseURL: new URL(page.url()).origin });
  const operator = await context.newPage();
  try {
    await signInDirectory(operator, 'directory-member@example.test');
    await expect(attention(operator).getByRole('link')).toHaveCount(1);
    await expect(attention(operator).getByRole('link')).toHaveAttribute('href', deliveries);
    await expect(operator.getByText('Unconfirmed operations', { exact: true })).toHaveCount(0);
    expect((await operator.request.get(reconciliation)).status()).toBe(403);
    await attention(operator).getByRole('link').click();
    await expect(operator).toHaveURL(deliveries);
    await expect(operator.getByText('Receipt 71', { exact: true })).toBeVisible();
    await expect(operator.getByText('Receipt 73', { exact: true })).toBeVisible();
    await expect(operator.getByText('Receipt 72', { exact: true })).toHaveCount(0);
    const archivePage = await context.newPage();
    await archivePage.goto(tickets);
    await row(archivePage, 3).getByRole('checkbox').check();
    await button(archivePage, 'Archive tickets').click();
    const archive = archivePage.locator('.flint-action-dialog:modal');
    const archivePath = '/panel/tickets/collection-actions/archive';
    await submit(archive, 'Calculate', archivePath, 200);
    await archivePage.route('**' + archivePath, async route => {
      expect((await route.fetch()).status()).toBe(200);
      await route.abort();
    }, { times: 1 });
    await button(archive, 'Confirm').click();
    await expect(archive.getByRole('alert')).toHaveText('Result unknown.');
    await operator.goto(tickets);
    const before = await readRows(operator);
    expect(before.rows.find(ticket => ticket.id === '3').state).toBe('archive');
    const historyUrl = before.rows.find(ticket => ticket.id === '1').historyUrl;
    expect(historyUrl).toBe('/panel/tickets/1/history');
    await button(row(operator, 1), 'Move').click();
    const dialog = operator.getByRole('dialog', { name: 'Move selected tickets?' });
    await dialog.getByLabel('Queue').selectOption('support');

    await page.getByRole('tab', { name: 'Roles' }).click();
    const role = page.getByRole('listitem').filter({ has: page.getByText('support', { exact: true }) });
    await button(role, 'Edit').click();
    await grant('tickets.move').uncheck();
    await grant('tickets.archive').uncheck();
    await button(page, 'Save').click();
    await expect.poll(async () => (await readRows(operator)).action).toBeNull();
    expect((await readRows(operator)).rows[0].historyUrl).toBeUndefined();
    expect((await operator.request.get(historyUrl + '?cursor=routed-1')).status()).toBe(403);
    await submit(archive, 'Retry', archivePath, 403);
    await expect(archive.getByRole('alert')).toHaveText('Result unknown.');
    await submit(dialog, 'Move', '/panel/tickets/1/actions/move', 403);
    await expect(dialog).toHaveCount(0);
    await expect(button(operator, 'Move')).toHaveCount(0);
    expect((await readRows(page)).rows).toEqual(before.rows);
  } finally {
    await context.close();
  }
});

test('downloads a single manifest through the installed SDK on the custom order page', async ({ page }) => {
  await page.goto(orders);
  await row(page, 1).getByRole('checkbox').check();
  await button(page, 'Order manifest').click();
  const dialog = page.locator('.flint-action-dialog:modal');
  await expect(dialog).toContainText('Selected: 1');
  const pending = page.waitForEvent('download');
  const request = await submit(dialog, 'Confirm', '/panel/demo-orders/collection-actions/manifest', 200);
  expect(request.selection.records).toEqual([{ id: '1', revision: '2' }]);
  const download = await pending;
  expect(await readFile(await download.path(), 'utf8')).toBe('Order,Revision\n1,2\n');
  await expect(row(page, 1).getByRole('checkbox')).not.toBeChecked();
});

async function allTickets(page) {
  const data = await Promise.all([readRows(page), readRows(page, tickets, '?page=2')]);
  return data.flatMap(batch => batch.rows);
}

function archivedTicket({ historyUrl, ...ticket }) {
  // Archiving removes access to the intake log even for the operator who moved it.
  if (!ticket.closed) expect(historyUrl).toBe('/panel/tickets/' + ticket.id + '/history');
  return { ...ticket, state: 'archive', revision: String(Number(ticket.revision) + 1) };
}

test('retains explicit checks across Load more and refuses a stale retry without receipt lookup', async ({ page }) => {
  const list = '/panel/ticket-feed?sort=id';
  const path = '/panel/ticket-feed/collection-actions/archive';
  await page.goto(list);
  const before = await allTickets(page);
  const feed = before.filter(ticket => ticket.state !== 'archive');
  const records = page.getByRole('checkbox', { name: /^Select record / });
  const check = id => page.getByRole('checkbox', { name: 'Select record ' + id, exact: true });
  await expect(records).toHaveCount(5);
  await expect(check(10)).toHaveCount(0);
  await check(1).check();
  await button(page, 'Load more').click();
  await expect(records).toHaveCount(feed.length);
  await expect(check(1)).toBeChecked();
  await check(10).check();
  await button(page, 'Archive tickets').click();
  const dialog = page.locator('.flint-action-dialog:modal');
  await expect(dialog).toContainText('Selected: 2');
  const expected = ['1', '10'].map(id => ({ id, revision: feed.find(ticket => ticket.id === id).revision }));
  const plan = await submit(dialog, 'Calculate', path, 200);
  expect(plan.selection.mode).toBe('selected');
  expect(plan.selection.records).toEqual(expected);
  await expect(dialog.locator('[data-collection-summary]')).toHaveText('Tickets to archive: 2');

  const writes = [];
  await page.route('**' + path, async route => {
    writes.push(route.request().postDataJSON());
    if (writes.length > 1) return route.continue();
    const response = await route.fetch();
    expect(response.status()).toBe(200);
    expect((await response.json()).effect.notice).toBe('Archived tickets: 2');
    await route.abort();
  });
  await button(dialog, 'Confirm').click();
  const unknown = dialog.getByRole('alert');
  await expect(unknown).toHaveText('Result unknown.');
  expect(writes).toHaveLength(1);
  expect(writes[0].phase).toBe('apply');
  expect(writes[0].selection).toEqual(plan.selection);
  const committed = before.map(ticket => ['1', '10'].includes(ticket.id) ? archivedTicket(ticket) : ticket);
  expect(await allTickets(page)).toEqual(committed);
  for (const id of ['1', '10']) {
    expect((await page.request.get('/panel/tickets/' + id + '/history')).status()).toBe(403);
  }
  const retry = await submit(dialog, 'Retry', path, 409);
  expect(retry).toEqual(writes[0]);
  await expect(unknown).toHaveText('Result unknown.');
  await expect(button(dialog, 'Calculate')).toHaveCount(0);
  await expect(button(dialog, 'Confirm')).toHaveCount(0);
  expect(await allTickets(page)).toEqual(committed);
  expect(writes).toHaveLength(2);
});

test('retrieves a committed archive after a lost response without repeating the writes', async ({ page }) => {
  const path = '/panel/tickets/collection-actions/archive';
  const list = tickets + '?filter=inbox&sort=desc';
  await page.goto(list);
  const before = await allTickets(page);
  const inbox = before.filter(ticket => ticket.state === 'inbox');
  expect(inbox.length).toBeGreaterThan(0);
  await button(page, 'Archive tickets').click();
  const dialog = page.locator('.flint-action-dialog:modal');
  const scope = dialog.getByLabel('Records', { exact: true });
  const summary = dialog.locator('[data-collection-summary]');
  await expect(button(dialog, 'Calculate')).toBeDisabled();
  await scope.selectOption('allAccessible');
  await submit(dialog, 'Calculate', path, 200);
  await expect(summary).toHaveText('Tickets to archive: 10');
  await scope.selectOption('filtered');
  await expect(summary).toHaveCount(0);
  await expect(button(dialog, 'Confirm')).toHaveCount(0);
  const plan = await submit(dialog, 'Calculate', path, 200);
  expect(plan.selection.mode).toBe('filtered');
  expect(plan.selection.records).toBeUndefined();
  await expect(summary).toHaveText('Tickets to archive: ' + inbox.length);
  const writes = [];
  let committed;
  await page.route('**' + path, async route => {
    writes.push(route.request().postDataJSON());
    if (writes.length > 1) return route.continue();
    const response = await route.fetch();
    expect(response.status()).toBe(200);
    committed = await response.json();
    await route.abort();
  });
  await button(dialog, 'Confirm').click();
  await expect(dialog.getByRole('alert')).toHaveText('Result unknown.');
  await expect(scope).toBeDisabled();
  expect(writes).toHaveLength(1);
  expect(committed.effect.notice).toBe('Archived tickets: ' + inbox.length);
  const expected = before.map(ticket => ticket.state !== 'inbox' ? ticket : archivedTicket(ticket));
  expect(await allTickets(page)).toEqual(expected);
  const token = await page.locator('meta[name="csrf-token"]').getAttribute('content');
  const changed = await page.request.post(path, {
    headers: { Accept: 'application/json', 'X-CSRF-TOKEN': token },
    data: { ...writes[0], selection: { ...writes[0].selection, mode: 'allAccessible' } },
  });
  expect(changed.status()).toBe(409);
  const replay = page.waitForResponse(response => response.url().endsWith(path));
  await button(dialog, 'Retry').click();
  expect((await (await replay).json()).effect).toEqual(committed.effect);
  await expect(dialog).toHaveCount(0);
  await expect(page.getByText('No records', { exact: true })).toBeVisible();
  await expect(page).toHaveURL(list);
  expect(await allTickets(page)).toEqual(expected);
  expect(writes).toEqual([writes[0], writes[0]]);
});
