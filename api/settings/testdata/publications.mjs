import assert from 'node:assert/strict'
import { pathToFileURL } from 'node:url'
import { checkServiceKeys, checkReader } from './service-keys.mjs'

const { FLINT_FORM_ORIGIN: origin, FLINT_FORM_LOGIN: login, FLINT_FORM_LOCALE: locale } = process.env
const { chromium } = await import(pathToFileURL(process.env.FLINT_PLAYWRIGHT_PACKAGE))
const password = process.env.FLINT_FORM_FIXTURE_PASSWORD
const index = '/admin/api-publications'
const record = index + '/catalog'
const headings = locale === 'ru' ? {
  title: 'Публикации API', edit: 'Изменить', save: 'Сохранить',
  limit: 'Лимит строк на странице', invalid: 'Выберите разрешённое для этой публикации значение.',
} : {
  title: 'API publications', edit: 'Edit', save: 'Save',
  limit: 'Maximum page size', invalid: 'Choose a value allowed for this publication.',
}

async function hostLogin(request, email) {
  const csrf = await request.get('/login')
  assert.equal(csrf.status(), 200)
  const response = await request.post('/login', {
    headers: { 'X-CSRF-Token': await csrf.json() }, data: { email, password },
  })
  assert.equal(response.status(), 204)
}

async function signIn(page) {
  const email = 'editor@example.test'
  if (login === 'laravel') {
    await hostLogin(page.request, email)
    return
  }
  await page.goto('/admin/login?lang=en')
  await page.getByLabel('Email', { exact: true }).fill(email)
  await page.getByLabel('Password', { exact: true }).fill(password)
  await page.getByRole('button', { name: 'Sign in to your account', exact: true }).click()
  await page.waitForURL('**/admin')
}

async function checkForm(page) {
  await signIn(page)
  const response = await page.goto(index)
  assert.equal(response.status(), 200)
  await page.getByRole('heading', { name: headings.title, exact: true }).waitFor()
  const row = page.getByRole('row').filter({ hasText: 'catalog' })
  await row.getByRole('link', { name: headings.edit, exact: true }).click()
  const limit = page.locator('#field-page_size')
  await limit.waitFor()
  await page.getByText(headings.limit, { exact: true }).waitFor()
  assert.equal(await limit.inputValue(), '10')
  const save = page.getByRole('button', { name: headings.save, exact: true })
  async function submit(value, redirect) {
    await limit.fill(value)
    const [patch] = await Promise.all([
      page.waitForResponse(r => r.request().method() === 'PATCH' &&
        r.request().headers().precognition !== 'true' && new URL(r.url()).pathname === record),
      save.click(),
    ])
    assert.equal(patch.status(), 303)
    assert.equal(new URL(patch.headers().location, origin).pathname, redirect)
  }
  await submit('11', record + '/edit')
  await page.getByText(headings.invalid, { exact: true }).waitFor()
  await submit('2', index)
  await page.waitForURL(url => url.pathname === index)
  await page.goto(record + '/edit')
  assert.equal(await limit.inputValue(), '2')
}

const browser = await chromium.launch()
try {
  const page = await browser.newPage({ baseURL: origin })
  page.setDefaultTimeout(8000)
  const errors = []
  page.on('pageerror', e => errors.push(e.message))
  try {
    await checkForm(page)
    await checkServiceKeys(page, locale)
    assert.deepEqual(errors, [])
    if (login === 'laravel') {
      const reader = await browser.newContext({ baseURL: origin })
      await hostLogin(reader.request, 'reader@example.test')
      assert.equal((await reader.request.get(index)).status(), 200)
      assert.equal((await reader.request.get(record + '/edit')).status(), 403)
      await checkReader(reader)
    }
  } catch (error) {
    console.error(new URL(page.url()).pathname, errors)
    throw error
  }
} finally {
  await browser.close()
}
