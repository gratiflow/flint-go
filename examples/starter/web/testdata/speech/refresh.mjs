import assert from 'node:assert/strict'
import { expect } from '@playwright/test'

// Use the installed panel and real Inertia navigation. Vary only the server
// record descriptors that would otherwise require separate locales and policies.
export async function refresh({ page, notes }) {
  const button = name => page.getByRole('button', { name, exact: true })
  const body = page.getByRole('textbox', { name: 'Body', exact: true })
  const stage = () => button('Stage Body').click()
  const reload = () => page.evaluate(() => window.reloadForm())
  async function stale() {
    await page.waitForFunction(() => window.insertion.signal.aborted)
    assert.equal(await page.evaluate(() => window.insertion.insert('late')), 'stale')
  }

  let mode = 'language'
  await page.route('**' + notes + '/1/edit', async route => {
    if (!route.request().headers()['x-inertia']) return route.fallback()
    const response = await route.fetch()
    const data = await response.json()
    const { record, resource } = data.props
    const title = resource.fields.find(field => field.key === 'title')
    const body = resource.fields.find(field => field.key === 'body')
    if (mode === 'language') {
      title.translationInput = { locale: 'en', source: 'title', sourceLocale: 'en' }
      body.translationInput = { ...title.translationInput, locale: 'ru' }
    } else if (mode === 'record') record.id = '2'
    else if (mode === 'revision') record.revision = 'r2'
    else if (mode === 'snapshot') record.snapshot = 'new-snapshot'
    else if (mode === 'inactive') resource.presentation.rules = { body: { editableWhen: { field: 'title', equals: 'locked' } } }
    else if (mode === 'denied') body.update = false
    else if (mode === 'ru' || mode === 'en') {
      const revision = String(BigInt(data.props.localeRevision ?? '0') + (mode === 'ru' ? 1n : 2n))
      Object.assign(data.props, { locale: mode, localeRevision: revision, feedbackMessages: {}, localeMessages: {} })
      data.onceProps = Object.fromEntries(['feedbackMessages', 'localeMessages'].map(prop =>
        [`flint.${prop}.${mode}.${revision}`, { prop }]))
    }
    await route.fulfill({ response, json: data })
  })
  await reload()
  const language = page.getByRole('combobox', { name: 'Record language' })
  await language.selectOption('ru')
  await stage()
  await language.selectOption('en')
  await expect(button('Stage Body')).toHaveCount(0)
  await language.selectOption('ru')
  await stale()
  await expect(body).toHaveValue('Comment text')

  for (const change of ['ordinary', 'record', 'ordinary', 'revision', 'ordinary', 'snapshot', 'ordinary', 'inactive', 'denied']) {
    mode = change
    await stage()
    await reload()
    await stale()
    if (change === 'inactive' || change === 'denied') {
      await expect(button('Stage Body')).toHaveCount(0)
      if (change === 'inactive') await expect(body).toBeDisabled()
      mode = 'ordinary'
      await reload()
    }
    await expect(body).toHaveValue('Comment text')
  }

  for (const locale of ['ru', 'en']) {
    await stage()
    mode = locale
    await reload()
    await expect(page.locator('html')).toHaveAttribute('lang', locale)
    await stale()
  }

  // Inspect the signal during submission, before the next page can unmount.
  await body.fill('Submit')
  await stage()
  const submitted = page.waitForResponse(response => response.request().method() === 'PATCH' && response.status() === 303)
  assert.equal(await button('Save').evaluate(save => {
    const { signal } = window.insertion
    const live = !signal.aborted
    save.click()
    return live && signal.aborted
  }), true)
  await submitted
  await page.waitForURL(url => url.pathname === notes)

  // Delay one actual resolver request, preserving its original contents.
  const reads = []
  const pending = Promise.withResolvers()
  await page.route('**' + notes + '/action-forms/review', async route => {
    reads.push(route.request().postDataJSON())
    if (reads.length === 2) await pending.promise
    await route.continue()
  })
  await button('Row actions').click()
  await page.locator('.flint-list-popover:popover-open').getByRole('button', { name: 'Review', exact: true }).click()
  await stage()
  assert.equal(reads.length, 1)
  await page.getByRole('textbox', { name: 'Source', exact: true }).fill('driver')
  await expect(button('Stage Body')).toHaveCount(0)
  await stale()
  await expect.poll(() => reads.length).toBe(2)
  pending.resolve()
  await stage()
  assert.equal(await page.evaluate(() => window.insertion.insert('accepted')), 'applied')
  await expect(body).toHaveValue('accepted')
  await expect(button('Stage Body')).toBeVisible()
  assert.deepEqual(reads.map(read => read.changed), [undefined, 'source', 'body'])
  assert.deepEqual(reads[2].values, { source: 'driver', body: 'accepted' })
}
