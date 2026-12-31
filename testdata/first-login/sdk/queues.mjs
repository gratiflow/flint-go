import { execFileSync } from 'node:child_process'
import { expect } from '@playwright/test'

export async function checkQueues(page, panel, station, menu, button) {
  const [docker, ...args] = JSON.parse(process.env.FLINT_TEST_PSQL)
  expect(station).toMatch(/^(react|vue):(?:\/office:(?:host|independent)|\/:independent)$/)
  const records = () => JSON.parse(execFileSync(docker, args, {
    input: `SELECT json_agg(t ORDER BY id) FROM desk_tickets t WHERE station = '${station}'`,
    encoding: 'utf8',
  }))
  const initial = records()
  expect(initial.map(t => [t.name, t.status, t.revision])).toEqual([
    ['Priority north', 'confirmed', 1], ['Priority south', 'confirmed', 1],
    ['Regional north', 'processing', 1], ['Regional south', 'processing', 1],
  ])
  const [first, , , last] = initial
  const path = panel + '/order-desk'
  const origin = new URL(page.url()).origin
  const root = path + '/_widgets/'
  const confirmed = page.getByRole('region', { name: 'Confirmed', exact: true })
  const processing = page.getByRole('region', { name: 'Processing', exact: true })
  const card = processing.getByRole('article', { name: 'Ticket ' + last.id, exact: true })
  const trigger = scope => scope.getByTitle('Edit Name in table', { exact: true })
  const input = scope => scope.getByRole('textbox', { name: 'Name', exact: true })
  const search = scope => scope.getByRole('searchbox', { name: 'Search', exact: true })
  const reads = []
  const writes = []
  const track = request => {
    const url = new URL(request.url())
    if (request.method() === 'GET') {
      if ([root + 'confirmed', root + 'processing'].includes(url.pathname)) reads.push(url.pathname.slice(root.length) + url.search)
    } else if (url.pathname.startsWith(root) || url.pathname.startsWith(panel + '/tickets/')) {
      writes.push([request.method(), url.pathname + url.search, request.postDataJSON()])
    }
  }
  page.on('request', track)
  const source = 'confirmed?filter.search=north'
  const target = 'processing?filter.search=south'
  const expectedReads = []
  function checkReads(...expected) {
    expectedReads.push(...expected)
    expect([...reads].sort()).toEqual([...expectedReads].sort())
  }
  async function checkSearch() {
    await expect(search(confirmed)).toHaveValue('north')
    await expect(search(processing)).toHaveValue('south')
    await expect(confirmed.locator('tbody tr')).toHaveCount(1)
    await expect(processing.getByRole('article')).toHaveCount(1)
    await expect(trigger(card)).toHaveText(last.name)
    await expect(page).toHaveURL(origin + path)
  }

  await menu.getByRole('link', { name: 'Order desk', exact: true }).click()
  await expect(page).toHaveURL(origin + path)
  await expect(trigger(confirmed)).toHaveText(['Priority north', 'Priority south'])
  await expect(trigger(processing)).toHaveText(['Regional north', 'Regional south'])
  await expect(processing.getByRole('article')).toHaveCount(2)
  await expect(processing.getByRole('table')).toHaveCount(0)
  checkReads('confirmed', 'processing')

  await search(processing).fill('south')
  await search(processing).press('Enter')
  await expect(processing.getByRole('article')).toHaveCount(1)
  await expect(trigger(card)).toHaveText(last.name)
  await expect(search(confirmed)).toHaveValue('')
  await expect(confirmed.locator('tbody tr')).toHaveCount(2)
  checkReads(target)
  await search(confirmed).fill('north')
  await search(confirmed).press('Enter')
  await checkSearch()
  await expect(trigger(confirmed)).toHaveText(first.name)
  checkReads(source)

  const savePath = root + 'confirmed/' + first.id
  const expectedWrites = []
  async function save(name) {
    const revision = String(expectedWrites.length + 1)
    await trigger(confirmed).click()
    await input(confirmed).fill(name)
    const result = page.waitForResponse(r => r.url() === origin + savePath && r.request().method() === 'PATCH')
    await button('Save', confirmed).click()
    expect((await result).status()).toBe(200)
    await expect(trigger(confirmed)).toHaveText(name)
    expectedWrites.push(['PATCH', savePath, { revision, values: { name } }])
    expect(writes).toEqual(expectedWrites)
  }

  // Wait for the sibling's response separately. Its search is independent
  // of the committed row and must survive the refresh unchanged.
  const refreshed = page.waitForResponse(r => r.url() === origin + root + target)
  await save('Priority north A')
  expect((await refreshed).status()).toBe(200)
  await checkSearch()
  checkReads(source, target)

  await trigger(card).click()
  await input(card).fill('Unsubmitted draft')
  await save('Priority north B')
  await expect(input(card)).toHaveValue('Unsubmitted draft')
  checkReads(source)
  const deferred = page.waitForResponse(r => r.url() === origin + root + target)
  await button('Cancel', card).click()
  expect((await deferred).status()).toBe(200)
  await checkSearch()
  checkReads(target)

  await page.route(origin + root + target, route => route.fulfill({ status: 503, json: {} }), { times: 1 })
  await save('Priority north C')
  const failure = page.getByRole('alert').filter({ hasText: 'Processing' })
  await expect(failure).toContainText('Unable to load widget.')
  checkReads(source, target)
  const retry = page.waitForResponse(r => r.url() === origin + root + target)
  await button('Retry', failure).click()
  expect((await retry).status()).toBe(200)
  await expect(failure).toHaveCount(0)
  await checkSearch()
  checkReads(target)
  expect(writes).toEqual(expectedWrites)

  // Cancel creates a fresh history entry. Back restores an existing one.
  // Both must reconstruct each query once, without appending duplicate cards.
  for (const exit of ['Cancel', 'Back']) {
    await card.getByRole('link', { name: 'Edit', exact: true }).click()
    await expect(page).toHaveURL(url => url.pathname === root + 'processing/' + last.id + '/edit')
    await expect(page.getByRole('textbox', { name: /^Name\b/ })).toHaveValue(last.name)
    if (exit === 'Cancel') await page.getByRole('link', { name: 'Cancel', exact: true }).click()
    else await page.goBack()
    await checkSearch()
    await expect(trigger(confirmed)).toHaveText('Priority north C')
    checkReads(source, target)
  }
  expect(writes).toEqual(expectedWrites)
  expect(records()).toEqual([{ ...first, name: 'Priority north C', revision: 4 }, ...initial.slice(1)])
  page.off('request', track)
  return station
}
