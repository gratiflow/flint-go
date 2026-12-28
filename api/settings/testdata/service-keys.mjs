import assert from 'node:assert/strict'

const path = '/admin/settings/service-keys'

export async function checkReader(reader) {
  const page = await reader.newPage()
  assert.equal((await page.goto(path)).status(), 200)
  await page.getByRole('heading', { name: 'CRM' }).waitFor()
  assert.equal(await page.locator('.flint-service-keys button').count(), 0)
  const csrf = await (await reader.request.get('/login')).json()
  const response = await reader.request.post(path, {
    headers: { 'X-CSRF-Token': csrf }, data: { action: 'create', name: 'Denied' },
  })
  assert.equal(response.status(), 403)
}

export async function checkServiceKeys(page, locale) {
  const ru = locale === 'ru'
  const labels = ru ? ['Создать клиента', 'Выпустить ключ', 'Заменить ключ', 'Подтвердить ротацию', 'Отозвать ключ']
    : ['Create client', 'Issue key', 'Rotate key', 'Confirm rotation', 'Revoke key']
  await page.goto('/admin/settings')
  const link = page.locator('a[href="' + path + '"]').first()
  await link.click()
  await page.waitForURL(url => url.pathname === path)
  const secret = page.locator('.flint-api-token-secret')
  const button = name => page.getByRole('button', { name, exact: true })
  const dialog = page.getByRole('dialog')
  const values = []
  // Keep interception installed across reloads. Switching it off as soon
  // as the POST responds can strand the following navigation.
  const posts = []
  let pending
  let reload
  const hold = async route => {
    const request = route.request()
    if (request.method() === 'POST') {
      posts.push(request)
      await pending?.promise
    } else if (request.isNavigationRequest()) {
      await reload?.promise
    }
    await route.continue()
  }
  await page.route(path, hold)
  async function action(index, target, name) {
    const title = labels[index]
    await button(target ? title + ' · ' + target : title).click()
    if (name) {
      await dialog.locator('[name="name"]').fill(name)
      await dialog.locator('[value="catalog:read"]').check()
    }
    const withSecret = index === 1 || index === 2
    const before = posts.length
    pending = Promise.withResolvers()
    const loaded = withSecret ? undefined : page.waitForEvent('domcontentloaded')
    const submitted = page.waitForResponse(r => r.request().method() === 'POST' && new URL(r.url()).pathname === path)
    try {
      await dialog.locator('button[type="submit"]').click()
      await dialog.locator('button[type="submit"]:disabled').waitFor()
      assert.equal(await dialog.locator('input:enabled').count(), 0)
      await dialog.locator('form').evaluate(form => form.requestSubmit())
    } finally {
      pending.resolve()
    }
    const response = await submitted
    pending = undefined
    assert.equal(response.status(), 200)
    assert.match(response.headers()['cache-control'], /no-store/)
    assert.match(response.headers()['cache-control'], /private/)
    assert.equal(response.headers()['referrer-policy'], 'no-referrer')
    if (withSecret) {
      await secret.waitFor()
      assert.equal(await dialog.count(), 0)
      const region = page.getByRole('region', { name: ru ? 'Сохраните ключ сейчас' : 'Save your key now' })
      const copy = region.getByRole('button', { name: ru ? 'Скопировать ключ' : 'Copy key' })
      assert.ok(await copy.evaluate(el => el === document.activeElement))
      await page.evaluate(() => { Object.defineProperty(navigator, 'clipboard', { configurable: true, value: undefined }) })
      await page.keyboard.press('Enter')
      await region.getByRole('alert').waitFor()
      await page.keyboard.press('Escape')
      await page.locator('.flint-service-keys .flint-api-tokens__toolbar p').click()
      assert.ok(await secret.isVisible())
      assert.ok(await button(labels[0]).isDisabled())
      const text = await secret.innerText()
      assert.ok(text.length > 20 && !values.includes(text))
      values.push(text)
      assert.ok(!await page.evaluate(token => JSON.stringify(history.state).includes(token), text))
      const req = response.request()
      const headers = req.headers()
      const replay = await page.request.post(path, { headers, data: req.postDataJSON() })
      assert.equal(replay.status(), 200)
      assert.match(replay.headers()['cache-control'], /private/)
      assert.match(replay.headers()['cache-control'], /no-store/)
      assert.equal(replay.headers()['referrer-policy'], 'no-referrer')
      const body = await replay.json()
      assert.ok(body.replayed === true && !('token' in body))
      // Observe the old document before the reload starts. Locator queries
      // issued during navigation would wait for the blocked response.
      const locked = Promise.withResolvers()
      const callbackName = 'onSecretCleared' + index
      await page.exposeFunction(callbackName, locked.resolve)
      await button(labels[0]).evaluate((create, callback) => {
        const observer = new MutationObserver(() => {
          if (document.querySelector('.flint-api-token-secret')) return
          observer.disconnect()
          void window[callback](create.isConnected && create.disabled)
        })
        observer.observe(document.body, { childList: true, subtree: true })
      }, callbackName)
      reload = Promise.withResolvers()
      try {
        await Promise.all([
          page.waitForEvent('domcontentloaded'),
          region.getByRole('button', { name: ru ? 'Закрыть' : 'Close', exact: true }).click(),
          Promise.all([
            page.waitForRequest(r => r.isNavigationRequest() && new URL(r.url()).pathname === path),
            locked.promise,
          ]).then(([, disabled]) => {
            assert.equal(disabled, true)
            reload.resolve()
          }),
        ])
      } finally {
        reload.resolve()
        reload = undefined
      }
    } else {
      await loaded
    }
    await dialog.waitFor({state: 'hidden'})
    assert.equal(posts.length, before + 1)
  }
  await action(0, '', 'CRM')
  await action(1, 'CRM', 'Warehouse')
  await action(2, 'Warehouse')
  if (process.env.FLINT_KEYS_SCREENSHOT) {
    await button(labels[3] + ' · Warehouse').waitFor()
    await page.screenshot({ path: process.env.FLINT_KEYS_SCREENSHOT })
  }
  await action(3, 'Warehouse')
  await button(labels[2] + ' · Warehouse').waitFor()
  await action(4, 'Warehouse')
  await page.getByText(ru ? 'Отозван' : 'Key revoked', {exact:true}).waitFor()
  await page.unroute(path, hold)
  const html = await page.content()
  for (const token of values) assert.ok(!html.includes(token))
}
