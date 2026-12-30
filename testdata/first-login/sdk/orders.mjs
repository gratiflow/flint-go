import { execFileSync } from 'node:child_process'
import { expect } from '@playwright/test'

export async function checkOrders(page, panel, station, menu, button) {
  const [docker, ...args] = JSON.parse(process.env.FLINT_TEST_PSQL)
  expect(station).toMatch(/^(react|vue):(?:\/office:(?:host|independent)|\/:independent)$/)
  const sql = input => execFileSync(docker, args, { input, encoding: 'utf8' }).trim()
  const records = () => JSON.parse(sql(`SELECT json_agg(o ORDER BY id) FROM desk_orders o WHERE station = '${station}'`))
  const initial = records()
  expect(initial.map(row => [row.name, row.region, row.amount, row.revision])).toEqual(
    Array.from({ length: 7 }, (_, i) => ['Parcel ' + (i + 1), i % 2 ? 'west' : 'east', 1001 + i, 1]))
  const [first, locked] = initial
  const key = 'desk-orders-' + station.split(':')[0]
  const path = panel + '/' + key
  const origin = new URL(page.url()).origin
  const desk = page.getByRole('region', { name: 'Order desk' })
  const card = row => desk.getByRole('article', { name: 'Order ' + row.id, exact: true })
  const row = name => desk.getByRole('row').filter({ hasText: name })
  const selected = desk.getByLabel('Selected orders')
  const views = desk.getByRole('combobox', { name: 'Saved views' })
  const dialog = page.getByRole('dialog')
  const trigger = scope => scope.getByTitle('Edit Name in table', { exact: true })
  const writes = []
  page.on('request', request => {
    const url = new URL(request.url())
    if (url.pathname.startsWith(panel + '/desk-orders') && request.method() !== 'GET') {
      writes.push([request.method(), url.pathname, request.postDataJSON()])
    }
  })
  async function showTable() {
    await expect(desk).toBeVisible()
    if (await button('Show table', desk).isVisible()) await button('Show table', desk).click()
    await expect(button('Show cards', desk)).toBeVisible()
  }
  async function checkLayout(amount, name = first.name) {
    await showTable()
    await expect(row(name)).toBeVisible()
    await expect(desk.getByRole('columnheader', { name: 'Amount' })).toHaveCount(amount ? 1 : 0)
    await expect(row(name).getByText('$10.01', { exact: true })).toHaveCount(amount ? 1 : 0)
    await expect(row(locked.name)).not.toContainText('$10.02')
    await expect(trigger(row(name))).toHaveCount(1)
    await expect(trigger(row(locked.name))).toHaveCount(0)
    await button('Show cards', desk).click()
    await expect(card(first)).toContainText(name)
    await expect(card(locked)).toContainText(locked.name)
    await expect(card(first).getByLabel('Order amount')).toHaveText(amount ? '$10.01' : '')
    await expect(card(first).locator('dt')).toHaveText(amount ? ['Name', 'Region', 'Amount'] : ['Name', 'Region'])
    await expect(card(first).locator('dd').getByText('$10.01', { exact: true })).toHaveCount(amount ? 1 : 0)
    await expect(card(locked).getByLabel('Order amount')).toHaveText('')
    await expect(card(locked)).not.toContainText('$10.02')
    await expect(card(first).locator('strong')).toHaveText(name)
    await expect(trigger(card(first).locator('strong'))).toHaveCount(0)
    await expect(trigger(card(first))).toHaveCount(1)
    await expect(trigger(card(locked))).toHaveCount(0)
  }

  const reads = []
  const track = request => {
    if (new URL(request.url()).pathname === path && request.method() === 'GET') reads.push(request.url())
  }
  page.on('request', track)
  await menu.getByRole('link', { name: 'Desk orders' }).click()
  await expect(page).toHaveURL(origin + path)
  await checkLayout(true)
  await expect(page.getByRole('main')).toHaveCount(1)
  await expect(page.getByRole('searchbox')).toHaveCount(1)
  await expect(page.locator('form').filter({ has: button('Apply filters') })).toHaveCount(1)
  await page.setViewportSize({ width: 390, height: 844 })
  const keyboardSearch = page.getByRole('searchbox')
  await keyboardSearch.focus()
  await page.keyboard.press('Tab')
  await expect(button('Search')).toBeFocused()
  await expect(card(first)).toBeVisible()
  await page.setViewportSize({ width: 1280, height: 800 })
  page.off('request', track)
  expect(reads).toEqual([origin + path])
  const editFirst = button('Edit first order', desk)
  await expect(editFirst).toHaveAttribute('id', 'edit-order-' + first.id)
  await editFirst.click()
  await expect(page).toHaveURL(origin + path + '/' + first.id + '/edit')
  await expect(dialog).toBeVisible()
  await expect(dialog).toHaveAttribute('data-surface', panel ? 'drawer' : 'modal')
  await expect(dialog.getByRole('textbox', { name: /^Name\b/ })).toHaveValue(first.name)
  await dialog.getByRole('link', { name: 'Cancel', exact: true }).click()
  await expect(page).toHaveURL(origin + path)
  await expect(dialog).toHaveCount(0)
  await expect(editFirst).toBeFocused()
  expect(writes).toEqual([])
  expect(records()).toEqual(initial)
  await button('Show cards', desk).click()
  await button('View', card(first)).click()
  await expect(dialog).toContainText(first.name)
  await button('Close', dialog).click()
  await expect(dialog).toHaveCount(0)
  if (panel) {
    // Both east orders are editable. Select the second so a fallback to the
    // first available row cannot pass by matching the count alone.
    const chosen = initial[2]
    await card(chosen).getByRole('checkbox').check()
    await expect(selected).toHaveText('1')
    await button('Batch edit (1)', desk).click()
    const batch = desk.getByRole('region', { name: 'Batch edit', exact: true })
    const cells = batch.locator('tbody').getByRole('textbox')
    async function checkBatchFill(value) {
      await expect(desk.getByRole('article')).toHaveCount(0)
      await expect(cells).toHaveCount(2)
      await expect(cells.first()).toHaveValue(first.name)
      await expect(cells.last()).toHaveValue(chosen.name)
      await expect(batch.getByRole('row').filter({ hasText: locked.name })).toContainText('Read-only')
      await batch.getByRole('textbox', { name: 'Value', exact: true }).fill(value)
      await button('Apply to selected (1)', batch).click()
      await expect(cells.last()).toHaveValue(value)
      await expect(cells.first()).toHaveValue(first.name)
      await expect(batch.getByText('Edited rows: 1', { exact: true })).toBeVisible()
    }
    await checkBatchFill('Before refresh')
    await cells.last().press('Escape')
    await expect(cells.last()).toHaveValue(chosen.name)
    const refreshed = page.waitForResponse(r => r.url() === origin + path && r.request().method() === 'GET')
    await button('Refresh', desk).click()
    expect((await refreshed).status()).toBe(200)
    await expect(button('Refresh', desk)).toBeEnabled()
    await checkBatchFill('After refresh')
    await button('Close batch edit', batch).click()
    await button('Discard changes', dialog).click()
    await expect(batch).toHaveCount(0)
    await expect(card(chosen)).toContainText(chosen.name)
    expect(writes).toEqual([])
    expect(records()).toEqual(initial)

    await button('Select loaded orders', desk).click()
    await expect(selected).toHaveText('2')
    await expect(card(locked).getByRole('checkbox')).toHaveCount(0)
    await expect(card(first).getByRole('checkbox')).toBeChecked()
    await card(initial[2]).getByRole('checkbox').uncheck()
    await expect(selected).toHaveText('1')
    await button('Show table', desk).click()
    await expect(row(first.name).getByRole('checkbox')).toBeChecked()
    await button('Mark orders (1)', desk).click()
    await expect(dialog).toContainText('Records affected: 1')
    await button('Cancel', dialog).click()
  } else {
    await expect(button('Batch edit', desk)).toHaveCount(0)
    await button('Load more', desk).click()
    await expect(desk.getByRole('article')).toHaveCount(6)
    await expect(card(first)).toBeVisible()
    await expect(card(initial[5])).toContainText('Parcel 6')
    await button('Load more', desk).click()
    await expect(desk.getByRole('article')).toHaveCount(7)
    await expect(button('Load more', desk)).toHaveCount(0)
  }
  const search = page.getByRole('searchbox', { name: 'Search', exact: true })
  await search.fill('Parcel 3')
  await search.press('Enter')
  await expect(page).toHaveURL(url => url.searchParams.get('filter.search') === 'Parcel 3')
  await showTable()
  await expect(row('Parcel 3')).toBeVisible()
  await expect(row(first.name)).toHaveCount(0)
  await expect(selected).toHaveText('0')
  await expect(desk.getByRole('button', { name: /Mark orders/ })).toHaveCount(0)
  await button('Clear search').click()
  await expect(row(first.name)).toBeVisible()
  await expect(search).toBeFocused()
  await page.getByRole('combobox', { name: 'Region' }).selectOption('east')
  await button('Apply filters').click()
  await expect(page).toHaveURL(url => url.searchParams.get('filter.region') === 'east')
  await expect(row(locked.name)).toHaveCount(0)
  const column = desk.getByRole('columnheader', { name: 'Name', exact: true })
  await button('Name', column).click()
  await expect(column).toHaveAttribute('aria-sort', 'ascending')
  await button('Name', column).click()
  await expect(column).toHaveAttribute('aria-sort', 'descending')
  await expect(desk.locator('tbody tr').first()).toContainText('Parcel 7')
  if (panel) {
    await desk.getByRole('link', { name: 'Next', exact: true }).click()
    await expect(page).toHaveURL(url => url.searchParams.get('page') === '2')
    await expect(row(first.name)).toBeVisible()
    await row(first.name).getByRole('checkbox').check()
    await expect(selected).toHaveText('1')
  }
  const address = page.url()
  expect(Object.fromEntries(new URL(address).searchParams)).toMatchObject({ 'filter.region': 'east', sort: '-name' })
  await menu.getByRole('link', { name: 'Assignments', exact: true }).click()
  await expect(page.getByRole('row').filter({ hasText: 'bea' })).toBeVisible()
  await expect(desk).toHaveCount(0)
  await page.goBack()
  await expect(page).toHaveURL(address)
  await expect(selected).toHaveText('0')
  await expect(row(panel ? first.name : 'Parcel 7')).toBeVisible()
  await page.goto(address)
  await expect(column).toHaveAttribute('aria-sort', 'descending')
  await expect(row(panel ? first.name : 'Parcel 7')).toBeVisible()
  await page.goto(path)

  async function savePreference(interact) {
    const pending = page.waitForResponse(r => r.url().endsWith('/settings/workspace')
      && r.request().method() === 'POST' && r.request().postDataJSON().key === 'grid:' + key)
    await interact()
    const result = await pending
    expect(result.status()).toBe(200)
    return (await result.json()).value.active
  }
  async function saveView(name, visible) {
    await button('Customize view', desk).click()
    const amount = dialog.getByRole('checkbox', { name: 'Amount' })
    await savePreference(() => amount.setChecked(visible))
    await dialog.getByRole('textbox', { name: 'View name' }).fill(name)
    const id = await savePreference(() => button('Save as new', dialog).click())
    await button('Done', dialog).click()
    expect(id).toMatch(/^user:/)
    return id
  }
  const compact = panel ? await saveView('No amount', false) : 'compact'
  const full = panel ? await saveView('With amount', true) : 'full'
  if (!panel) {
    await button('Customize view', desk).click()
    await expect(button('Save as new', dialog)).toHaveCount(0)
    await button('Done', dialog).click()
  }
  for (const id of [compact, full]) {
    const updated = page.waitForResponse(r => r.request().method() === 'GET' && new URL(r.url()).pathname === path)
    const select = () => views.selectOption(id)
    if (panel) await savePreference(select)
    else await select()
    expect((await updated).status()).toBe(200)
    if (!panel) await expect(page).toHaveURL(url => url.searchParams.get('view') === id)
    await expect(views).toHaveValue(id)
    await checkLayout(id === full)
    await page.reload()
    await expect(views).toHaveValue(id)
    await checkLayout(id === full)
  }

  // The editable name disappears from the table row's text while the input is open.
  for (const [scope, next] of [[card(first), 'Show table'], [desk.locator('tbody tr').first(), 'Show cards']]) {
    const toggle = button(next, desk)
    const draft = scope.getByRole('textbox', { name: 'Name', exact: true })
    await expect(trigger(scope)).toHaveText(first.name)
    await trigger(scope).click()
    await expect(toggle).toBeDisabled()
    await expect(editFirst).toBeDisabled()
    await draft.fill('Draft')
    await expect(views).toBeDisabled()
    await expect(button('Customize view', desk)).toBeDisabled()
    await toggle.evaluate(control => control.click())
    await expect(draft).toHaveValue('Draft')
    await menu.getByRole('link', { name: 'Assignments', exact: true }).click()
    await button('Stay', dialog).click()
    await expect(draft).toHaveValue('Draft')
    await button('Cancel', scope).click()
    await expect(trigger(scope)).toBeFocused()
    await expect(views).toBeEnabled()
    await expect(toggle).toBeEnabled()
    await toggle.click()
    expect(writes).toEqual([])
  }
  expect(records()).toEqual(initial)

  const editable = card(first)
  const input = editable.getByRole('textbox', { name: 'Name', exact: true })
  const save = button('Save', editable)
  const savePath = id => panel + '/desk-orders/' + id + '/save'
  const target = origin + savePath(first.id)
  async function submit(name, status) {
    await input.fill(name)
    const pending = page.waitForResponse(r => r.url() === target && r.request().method() === 'POST')
    await save.click()
    const response = await pending
    expect(response.status()).toBe(status)
    return response.request()
  }
  await trigger(editable).click()
  const invalid = await submit('Reserved', 422)
  await expect(editable.getByRole('alert')).toHaveText('Choose another name.')
  await expect(input).toHaveValue('Reserved')
  await expect(input).toBeEditable()
  const headers = { ...invalid.headers() }
  delete headers['content-length']
  const change = { headers, data: { values: { name: 'Delivered' }, revision: '1' } }
  expect((await page.request.post(savePath(locked.id), change)).status()).toBe(403)

  // Simulate a stale client. The server, not a mock response, detects the conflict.
  await page.route(target, route => route.continue({ postData: JSON.stringify({ ...change.data, revision: '9' }) }), { times: 1 })
  await submit('Delivered', 409)
  await expect(editable.getByRole('alert')).toContainText('The record changed.')
  await expect(save).toBeDisabled()
  await button('Cancel', editable).click()
  expect(records()).toEqual(initial)

  // Fail the first read after a committed write. Refresh must never repeat the POST.
  await trigger(editable).click()
  await page.route(url => url.pathname === path, route => route.abort(), { times: 1 })
  await submit('Delivered', 200)
  await expect(editable.getByRole('alert')).toContainText('Saved. Reload the list')
  await button('Refresh list', editable).click()
  await expect(desk).toContainText('Delivered')
  await page.reload()
  await expect(row('Delivered')).toBeVisible()
  expect(writes).toEqual(['Reserved', 'Delivered', 'Delivered'].map(name =>
    ['POST', savePath(first.id), { values: { name }, revision: '1' }]))
  const expected = [{ ...first, name: 'Delivered', revision: 2 }, ...initial.slice(1)]
  expect(records()).toEqual(expected)

  // Restore an old named layout after the account loses read access to Amount.
  sql(`DELETE FROM desk_grants WHERE station = '${station}'`)
  await page.reload()
  await expect(views).toHaveValue(full)
  await checkLayout(false, 'Delivered')
  await button('Customize view', desk).click()
  await expect(dialog.getByRole('checkbox', { name: 'Amount' })).toHaveCount(0)
  await button('Done', dialog).click()
  expect(records()).toEqual(expected)
  return station
}
