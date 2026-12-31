import { createHash } from 'node:crypto'
import { readFileSync } from 'node:fs'
import { chromium, expect } from '@playwright/test'

import { checkOrders } from './orders.mjs'
import { checkQueues } from './queues.mjs'

const [origin, base, mode, digest, client] = process.argv.slice(2)
const panel = base === '/' ? '' : base
const independent = mode === 'sdk-independent'
const password = readFileSync(0, 'utf8')
const browser = await chromium.launch()
try {
  const page = await browser.newPage({ baseURL: origin, locale: 'en-US' })
  page.setDefaultTimeout(10_000)
  const button = (name, root = page) => root.getByRole('button', { name, exact: true })
  const menu = page.getByRole('navigation', { name: 'Administration' })
  const home = menu.getByRole('link', { name: 'Home', exact: true })
  const desk = menu.getByRole('link', { name: 'Document desk', exact: true })
  const result = page.getByLabel('Result', { exact: true })
  const writes = page.getByLabel('Writes')
  const title = page.getByLabel('Document title')
  const notes = page.getByLabel('Notes', { exact: true })
  const dialog = page.getByRole('dialog')
  const changes = []
  const redirects = []
  const reports = []
  const errors = []
  page.on('pageerror', error => errors.push(error.stack || error.message))
  page.on('request', request => {
    const url = new URL(request.url())
    if (['/site/forward', '/site/next'].includes(url.pathname)) redirects.push(url.pathname)
    if (url.pathname.startsWith('/reports/')) reports.push(request)
    if (['/site/public', '/site/documents/17', panel + '/desk/title'].includes(url.pathname)
        && request.method() !== 'GET') changes.push(request.method() + ' ' + url.pathname)
  })
  await page.route('**/*', route => new URL(route.request().url()).origin === origin
    ? route.continue() : route.abort())

  async function login(name) {
    await page.getByLabel('Email', { exact: true }).fill(name + '@example.test')
    await page.getByLabel('Password', { exact: true }).fill(password)
    await button(name === 'owner' ? 'Sign in to your account' : 'Sign in').click()
  }

  async function edit(mode, text) {
    await page.getByLabel('Exit rule').selectOption(mode)
    await button('Edit title').click()
    await title.fill(text)
  }

  async function checkAssignments() {
    const list = panel + '/assignments'
    const row = page.getByRole('row').filter({ hasText: /alex|bea/ })
    const department = dialog.getByRole('combobox', { name: /Department/ })
    const employee = dialog.getByRole('combobox', { name: /Employee/ })
    const submitted = []
    const track = request => {
      const path = new URL(request.url()).pathname
      if (request.method() === 'POST' && path.startsWith(list + '/')) submitted.push(path)
    }
    page.on('request', track)
    async function perform(path, interact) {
      const response = page.waitForResponse(r => r.url() === origin + path && r.request().method() === 'POST')
      await interact()
      const done = await response
      expect(done.status(), path).toBe(200)
      return done.request()
    }
    const assign = list + '/action-forms/assign'
    const notify = list + '/action-forms/notify'
    await menu.getByRole('link', { name: 'Assignments', exact: true }).click()
    await expect(page).toHaveURL(origin + list)
    await expect(row).toContainText('alex')
    await expect(row.getByRole('link', { name: 'Edit', exact: true })).toHaveCount(0)
    await button('Row actions', row).click()
    await expect(button('Notify billing', row)).toHaveCount(0)
    const opened = await perform(assign, () => button('Assign employee', row).click())
    const { id, revision } = opened.postDataJSON()
    expect(String(revision)).toBe('1')
    await expect(department).toHaveValue('support')
    await expect(employee).toHaveValue('alex')
    // Same request and principal, different action policy. Check the positive
    // control too so a CSRF failure cannot pass the authorization assertion.
    const request = { headers: opened.headers(), data: opened.postData() }
    expect((await page.request.post(assign, request)).status()).toBe(200)
    expect((await page.request.post(notify, request)).status()).toBe(403)
    // Reopening a draft after a conflict has no changed key. The draft's
    // department still determines the choices, even when the row differs.
    const headers = { ...opened.headers() }
    delete headers['content-length']
    const review = await page.request.post(assign, {
      headers, data: { id, revision, values: { department: 'billing', employee: 'bea' } },
    })
    expect(review.status()).toBe(200)
    expect((await review.json()).choices.employee.map(item => item.value)).toEqual(['bea'])

    const changed = await perform(assign, () => department.selectOption('billing'))
    expect(changed.postDataJSON()).toMatchObject({ changed: 'department', values: { department: 'billing' } })
    await expect(employee).toHaveValue('')
    await expect(employee.getByRole('option', { name: 'Alex' })).toHaveCount(0)
    await employee.selectOption({ label: 'Bea' })
    const save = list + '/' + id + '/actions/assign'
    await perform(save, () => button('Assign employee', dialog).click())
    await expect(dialog).toHaveCount(0)
    await expect(row).toContainText('bea')
    await page.reload()
    await expect(row).toContainText('Billing')
    await button('Row actions', row).click()
    const reopened = await perform(assign, () => button('Assign employee', row).click())
    expect(reopened.postDataJSON()).toMatchObject({ id, revision: '2' })
    await expect(department).toHaveValue('billing')
    await expect(employee).toHaveValue('bea')
    await button('Close', dialog).click()
    await expect(dialog).toHaveCount(0)

    await button('Row actions', row).click()
    await perform(notify, () => button('Notify billing', row).click())
    await expect(department).toHaveValue('billing')
    await expect(employee).toHaveValue('bea')
    const effect = list + '/' + id + '/actions/notify'
    await perform(effect, () => button('Notify billing', dialog).click())
    await expect(dialog).toHaveCount(0)
    await expect(page.getByText('Notified billing employee bea', { exact: true })).toBeVisible()
    page.off('request', track)
    expect(submitted).toEqual([assign, assign, save, assign, notify, effect])
  }

  async function checkSite(signedOut = false) {
    await button('Check site').click()
    await expect(result).toHaveText(/^\[.*\]$/)
    const user = { id: independent ? '2' : '1', cookies: true, panelCookie: base === '/', binding: false, csrf: false }
    const optedIn = signedOut ? '401 signed out' : user
    const anonymous = { id: '', cookies: false, panelCookie: false, binding: false, csrf: false }
    const ordinary = independent ? anonymous : user
    const expected = [ordinary, ordinary, optedIn, optedIn, 'blocked', 'blocked']
    if (base === '/') expected.push('7', 'blocked', 'blocked', 403)
    expect(JSON.parse(await result.textContent())).toEqual(expected)
    expect(redirects).toEqual(signedOut ? ['/site/forward', '/site/forward'] : ['/site/forward'])
    if (base === '/') {
      const actual = reports.splice(0)
      expect(actual.map(r => [r.method(), new URL(r.url()).pathname])).toEqual([['GET', '/reports/7'], ['GET', '/reports/draft']])
      for (const request of actual) {
        const headers = await request.allHeaders()
        for (const name of ['cookie', 'x-csrf-token', 'x-xsrf-token', 'x-flint-session-binding']) {
          expect(name in headers).toBe(false)
        }
      }
      const counts = async () => (await page.request.get('/site/report-counts')).json()
      expect(await counts()).toEqual({ allowed: signedOut ? 2 : 1, foreign: 0 })
      if (signedOut) {
        // A normal request really reaches both the static route and the fallback.
        for (const url of ['/reports/42', '/reports/draft']) {
          expect(await (await page.request.get(url)).text()).toBe('ordinary site')
        }
        expect(await counts()).toEqual({ allowed: 2, foreign: 2 })
      }
    }
  }

  await page.goto('/staff/sign-in')
  if (independent) {
    await login('staff')
    await expect(page).toHaveURL(origin + panel + '/login')
    await expect(page.getByLabel('Password', { exact: true })).toBeVisible()
  }
  const [script] = await Promise.all([
    page.waitForResponse(response => response.request().resourceType() === 'script'
      && new URL(response.url()).pathname.endsWith('/app.js')),
    login(independent ? 'owner' : 'manager'),
  ])
  await expect(page.getByRole('heading', { name: 'Dashboard' })).toBeVisible()
  expect(createHash('sha256').update(await script.body()).digest('hex')).toBe(digest)
  await desk.click()
  await expect(page).toHaveURL(origin + panel + '/desk')
  await expect(page.getByRole('row').filter({ hasText: 'Field notes' })).toBeVisible()
  await checkSite()
  await button('Read attachment').click()
  await expect(result).toHaveText(/started\s+finished\s+attachment;.*notes\.txt.*Draft attachment/)
  await expect(result).toContainText(independent ? 'flint-admin' : 'laravel')

  // Closing one editor leaves the other draft and its navigation guard intact.
  await notes.fill('Parent draft')
  await edit('standard', 'Nested draft')
  await button('Close editor').click()
  await button('Cancel', dialog).click()
  await expect(title).toHaveValue('Nested draft')
  await button('Close editor').click()
  await button('Discard changes', dialog).click()
  await expect(title).toHaveCount(0)
  await home.click()
  await button('Cancel', dialog).click()
  await expect(notes).toHaveValue('Parent draft')
  await notes.fill('')

  await edit('save', 'Conflict')
  await button('Close editor').click()
  await button('Stay', dialog).click()
  await button('Close editor').click()
  await button('Save and leave', dialog).click()
  await expect(result).toHaveText('409 Title taken')
  await expect(title).toHaveValue('Conflict')
  await expect(writes).toHaveText('0')
  await title.fill('First revision')
  await button('Close editor').click()
  await button('Save and leave', dialog).click()
  await expect(title).toHaveCount(0)
  await expect(writes).toHaveText('1')
  await expect(page.getByRole('row').filter({ hasText: 'First revision' })).toBeVisible()

  // The server supplies a different address and verb for subsequent edits.
  await edit('save', 'Second revision')
  await home.click()
  await button('Save and leave', dialog).click()
  await expect(page).toHaveURL(origin + base)
  await desk.click()
  await expect(writes).toHaveText('2')
  await expect(page.getByRole('row').filter({ hasText: 'Second revision' })).toBeVisible()

  await edit('custom', 'Tentative')
  await button('Close editor').click()
  await expect(page.getByRole('group', { name: 'Allow local?' })).toBeVisible()
  await button('Keep draft').click()
  await home.click()
  await expect(page.getByRole('group', { name: 'Allow visit?' })).toBeVisible()
  // A second visit and Back during the same decision must not replace it.
  async function backAndRestore() {
    const restored = page.waitForEvent('framenavigated', frame =>
      frame === page.mainFrame() && frame.url() === origin + panel + '/desk')
    await page.evaluate(() => history.back())
    await restored
    await expect(title).toHaveValue('Tentative')
  }
  await home.click()
  await backAndRestore()
  await expect(page.getByRole('group', { name: 'Allow visit?' })).toBeVisible()
  await button('Fail decision').click()
  await expect(title).toHaveValue('Tentative')
  for (const choice of ['Keep draft', 'Allow exit']) {
    await page.evaluate(() => history.back())
    await expect(page.getByRole('group', { name: 'Allow history?' })).toBeVisible()
    if (choice === 'Keep draft') await backAndRestore()
    await button(choice).click()
    if (choice === 'Keep draft') {
      await expect(page).toHaveURL(origin + panel + '/desk')
      await expect(title).toHaveValue('Tentative')
    }
  }
  await expect(page.getByRole('heading', { name: 'Dashboard' })).toBeVisible()
  await page.evaluate(() => history.forward())
  await expect(page).toHaveURL(origin + panel + '/desk')
  await expect(writes).toHaveText('2')
  await expect(title).toHaveCount(0)
  if (independent) {
    await button('Sign out of site').click()
    await expect(result).toHaveText('204')
    await checkSite(true)
    await page.reload()
    await expect(page.getByRole('heading', { name: 'Document desk' })).toBeVisible()
  }
  expect(changes).toEqual(['POST ' + panel + '/desk/title', 'POST ' + panel + '/desk/title', 'PATCH /site/documents/17'])
  const cookies = await page.context().cookies()
  expect(cookies.filter(cookie => cookie.name === 'flint_admin_session').map(cookie => cookie.path))
    .toEqual(independent ? [base] : [])
  await checkAssignments()
  const station = await checkOrders(page, panel, client + ':' + base + ':' + mode.slice(4), menu, button)
  const checked = await checkQueues(page, panel, station, menu, button)
  expect(errors).toEqual([])
  console.log(`Desk, orders and queues passed ${checked} ${digest}`)
} finally {
  await browser.close()
}
