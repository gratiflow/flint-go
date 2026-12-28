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
  async function action(index, target, name) {
    const title = labels[index]
    await button(target ? title + ' · ' + target : title).click()
    if (name) {
      await dialog.locator('[name="name"]').fill(name)
      await dialog.locator('[value="catalog:read"]').check()
    }
    const [response] = await Promise.all([
      page.waitForResponse(r => r.request().method() === 'POST' && new URL(r.url()).pathname === path),
      dialog.locator('button[type="submit"]').click(),
    ])
    assert.equal(response.status(), 200)
    assert.match(response.headers()['cache-control'], /no-store/)
    if (index === 1 || index === 2) {
      const text = await secret.innerText()
      assert.ok(text.length > 20 && !values.includes(text))
      values.push(text)
      assert.ok(!await page.evaluate(token => JSON.stringify(history.state).includes(token), text))
      const req = response.request()
      const headers = req.headers()
      const replay = await page.request.post(path, { headers, data: req.postDataJSON() })
      assert.equal(replay.status(), 200)
      const body = await replay.json()
      assert.ok(body.replayed === true && !('token' in body))
      await dialog.locator('.flint-actions button').last().click()
    }
    await dialog.waitFor({state: 'hidden'})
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
  const html = await page.content()
  for (const token of values) assert.ok(!html.includes(token))
}
