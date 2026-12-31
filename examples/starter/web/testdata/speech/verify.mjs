import assert from 'node:assert/strict'
import { spawn } from 'node:child_process'
import { once } from 'node:events'
import { readFileSync, readdirSync, statSync } from 'node:fs'
import { join } from 'node:path'
import { createInterface } from 'node:readline'
import { chromium, expect } from '@playwright/test'
import { refresh } from './refresh.mjs'

const [work, client] = process.argv.slice(2)
const wav = join(work, 'test.wav')
const duration = Math.round(statSync(wav).size / 32) // 16-bit mono at 16 kHz
assert(duration > 2000 && duration < 15000, 'Use the short synthetic WAV from the Speech README')
const browser = await chromium.launch({
  executablePath: process.env.CHROMIUM_PATH,
  args: ['--use-fake-device-for-media-stream', '--use-fake-ui-for-media-stream',
    '--autoplay-policy=no-user-gesture-required', '--use-file-for-fake-audio-capture=' + wav],
})

function probe(controlled) {
  window.tracks = []
  window.requests = 0
  const getMedia = navigator.mediaDevices.getUserMedia.bind(navigator.mediaDevices)
  navigator.mediaDevices.getUserMedia = async constraints => {
    window.requests++
    if (window.deny) throw new DOMException('Refused', 'NotAllowedError')
    if (window.delay) await new Promise(resolve => { window.grant = resolve })
    const stream = await getMedia(constraints)
    window.tracks.push(...stream.getTracks())
    return stream
  }
  if (!controlled) return
  const record = MediaRecorder.prototype.start
  MediaRecorder.prototype.start = function (...args) {
    window.recorded = false
    this.addEventListener('dataavailable', event => { if (event.data.size) window.recorded = true })
    return record.apply(this, args)
  }
  const store = Cache.prototype.put
  Cache.prototype.put = function (...args) {
    if (window.full) throw new DOMException('Full', 'QuotaExceededError')
    return store.apply(this, args)
  }
  window.finishes = 0
  window.testDriver = {
    model: { id: 'fixture', version: 'v1', languages: ['en', 'ru'], files: [] },
    streaming: false, offline: true, supported: () => true,
    async open(_files, _language, partial) {
      window.partial = partial
      return {
        push() { throw new Error('Unexpected live audio') },
        finish() {
          window.finishes++
          return new Promise(resolve => { window.finish = resolve })
        },
        cancel() {},
      }
    },
  }
}

const button = (scope, name) => scope.getByRole('button', { name, exact: true })
const field = (page, name) => page.getByRole('textbox', { name, exact: true })
const tool = page => page.locator('[data-dictation]:not([data-dictation="idle"])')
const select = (input, start, end = start) => input.evaluate((element, [a, b]) => {
  element.focus()
  element.setSelectionRange(a, b)
}, [start, end])

async function stopped(page) {
  await page.waitForFunction(() => window.tracks.length > 0 && window.tracks.every(t => t.readyState === 'ended'))
}

async function submit(page, scope, label, method, path, values) {
  const submitted = page.waitForResponse(response =>
    response.request().method() === method && !response.request().headers().precognition &&
    new URL(response.url()).pathname === path)
  await button(scope, label).click()
  const response = await submitted
  assert.ok([200, 201, 303].includes(response.status()), method + ' ' + path + ' returned ' + response.status())
  const data = response.request().postDataJSON()
  for (const [key, value] of Object.entries(values)) assert.equal(data.values[key], value, key)
}

async function host(build, panel, mode, check) {
  const dist = join(work, client, build)
  const server = spawn(join(work, 'panel'), [], {
    cwd: work, stdio: ['ignore', 'pipe', 'inherit'],
    env: { ...process.env, CLIENT: client, PANEL: panel || '/', DIST: dist,
      TOOLS: mode === 'disabled' ? '' : 'enabled', REVIEW: mode === 'insertion' ? 'enabled' : '' },
  })
  const finished = once(server, 'exit')
  let context, page
  const requests = []
  const errors = []
  try {
    const lines = createInterface({ input: server.stdout })
    const [origin] = await Promise.race([once(lines, 'line'), finished.then(() => [])])
    assert.match(origin, /^http:\/\/127\.0\.0\.1:\d+$/)
    context = await browser.newContext({ baseURL: origin })
    page = await context.newPage()
    console.log(client, build, panel || '/', mode)
    page.setDefaultTimeout(15000)
    page.on('pageerror', error => errors.push(error.message))
    page.on('dialog', dialog => dialog.accept())
    context.on('request', request => requests.push(request))
    await context.route('**/*', route => {
      if (new URL(route.request().url()).origin === origin) return route.continue()
      errors.push('Off-origin request')
      return route.abort()
    })
    await context.addInitScript(probe, mode === 'controlled')
    const notes = panel + '/notes'
    const result = await page.goto(origin + notes + '/create')
    assert.equal(result.status(), 200)
    await expect(field(page, 'Title')).toBeEditable()
    const engine = () => requests.filter(request => /speech-engine|\/static\/speech\/|pcm\.worklet|\/worker-/.test(request.url()))
    assert.equal(engine().length, 0, 'Initial page fetched the engine or model')
    assert.equal(await page.evaluate(() => window.requests), 0)
    await check({ page, context, requests, notes, panel, dist, engine })
    assert.deepEqual(errors, [])
    for (const request of requests) {
      assert(!/private-partial|pending-draft/.test(request.url() + request.postData()), 'A draft left the client')
      assert(!/audio|multipart/.test(request.headers()['content-type'] ?? ''), 'Unexpected upload')
    }
    if (!['controlled', 'real'].includes(mode)) {
      assert.equal(engine().length, 0, 'An inactive extension was loaded')
      assert.equal(await page.evaluate(() => window.requests), 0)
    }
  } catch (error) {
    console.error('Browser errors:', errors, 'Controls:', await page?.getByRole('button').allTextContents())
    throw error
  } finally {
    await context?.close()
    server.kill()
    await finished
  }
}

async function manual({ page, notes }) {
  await expect(page.locator('[data-dictation]')).toHaveCount(0)
  await expect(page.getByRole('button', { name: /^Dictate / })).toHaveCount(0)
  await field(page, 'Title').pressSequentially('Manual')
  await submit(page, page, 'Save', 'POST', notes, { title: 'Manual' })
  await page.goto(notes + '/1/edit')
  await expect(field(page, 'Title')).toHaveValue('Manual')
}

async function insertion({ page, notes, panel }) {
  const title = field(page, 'Title')
  const body = field(page, 'Body')
  const stage = name => button(page, 'Stage ' + name).click()
  const insert = text => page.evaluate(value => window.insertion.insert(value), text)
  await expect(page.locator('button').filter({ hasText: 'Stage Details' })).toHaveCount(0)
  for (const [start, end, text, expected, cursor] of [
    [0, 0, 'X', 'XA😀C', 1], [1, 1, 'X', 'AX😀C', 2], [4, 4, 'X', 'A😀CX', 5],
    [1, 3, 'ю\nя', 'Aю яC', 4], [4, 4, '1234', 'A😀C1234', 8], [4, 4, '12345', 'A😀C12345', 9],
  ]) {
    await title.fill('A😀C')
    await select(title, start, end)
    await stage('Title')
    assert.equal(await insert(''), 'empty')
    assert.equal(await insert('12345678'), 'limit')
    await expect(title).toHaveValue('A😀C')
    assert.equal(await insert(text), 'applied')
    assert.equal(await insert('again'), 'stale')
    await expect(title).toHaveValue(expected)
    await expect(title).toBeFocused()
    await expect.poll(() => title.evaluate(input => [input.selectionStart, input.selectionEnd])).toEqual([cursor, cursor])
  }
  await body.fill('A')
  await stage('Body')
  await body.fill('B')
  await body.fill('A')
  const late = await insert('late')
  await expect(body).toHaveValue('A')
  assert.equal(late, 'stale')
  assert(await page.evaluate(() => window.insertion.signal.aborted))
  await stage('Body')
  await page.getByRole('tab', { name: 'More' }).click()
  await expect(button(page, 'Stage Details')).toBeVisible()
  await page.getByRole('tab', { name: 'Content' }).click()
  assert.equal(await insert('late'), 'stale')
  await stage('Body')
  assert.equal(await insert('B\nC'), 'applied')
  await submit(page, page, 'Save', 'POST', notes, { body: 'AB\nC' })
  await page.goto(notes + '/1/edit')
  await expect(body).toHaveValue('AB\nC')
  await select(body, 1, 2)
  await stage('Body')
  await page.getByRole('tab', { name: 'More' }).click()
  await page.getByRole('tab', { name: 'Content' }).click()
  assert.equal(await insert('late'), 'stale')
  await stage('Body')
  assert.equal(await insert('Z'), 'applied')
  await expect(body).toHaveValue('AZ\nC')
  await body.fill('AB\nC')
  await stage('Body')
  assert.equal(await insert('D'), 'applied')
  await submit(page, page, 'Save', 'PATCH', notes + '/1', { body: 'AB\nCD' })
  await page.goto(panel + '/restricted/1/edit')
  await expect(button(page, 'Stage Body')).toBeVisible()
  await expect(button(page, 'Stage Title')).toHaveCount(0)
  await expect(button(page, 'Stage Details')).toHaveCount(0)
  await expect(field(page, 'Body')).toHaveValue('AB\nCD')
  await page.goto(notes)
  const dialog = await openAction(page)
  await stage('Body')
  assert.equal(await insert('Comment text'), 'applied')
  await submit(page, dialog, 'Comment', 'POST', notes + '/1/actions/comment', { body: 'Comment text' })
  await page.goto(notes + '/1/edit')
  await expect(body).toHaveValue('Comment text')
  await refresh({ page, notes })
}

async function openAction(page) {
  await button(page, 'Row actions').click()
  await button(page.locator('.flint-list-popover:popover-open'), 'Comment').click()
  const dialog = page.locator('.flint-action-dialog:modal')
  await expect(dialog).toBeVisible()
  return dialog
}

async function start(page, name) {
  await button(page, 'Dictate ' + name).click()
  await button(tool(page), 'Start recording').click()
  await expect(button(tool(page), 'Stop')).toBeVisible()
}

async function holdResult(page) {
  await page.waitForFunction(() => window.recorded)
  const before = await page.evaluate(() => window.finishes)
  await button(tool(page), 'Stop').evaluate(button => { button.click(); button.click() })
  await page.waitForFunction(before => window.finishes > before, before)
  assert.equal(await page.evaluate(() => window.finishes), before + 1)
  await stopped(page)
}

async function preview(page) {
  await holdResult(page)
  await page.evaluate(() => window.finish('pending-draft'))
  await expect(field(page, 'Transcript')).toHaveValue('pending-draft')
  assert(await page.evaluate(() => !JSON.stringify(history.state).includes('pending-draft')))
}

async function controlled({ page, requests, notes, engine }) {
  const title = field(page, 'Title')
  const body = field(page, 'Body')
  const status = tool(page).getByRole('status')
  const cancel = button(tool(page), 'Cancel')
  const startButton = button(tool(page), 'Start recording')
  await body.fill('A')
  await button(page, 'Dictate Body').press('Enter')
  await expect(button(tool(page), 'Install')).toBeVisible()
  await expect(cancel).toBeFocused()
  assert(engine().some(request => request.url().includes('speech-engine')))
  await page.evaluate(() => { window.full = true })
  await button(tool(page), 'Install').click()
  await expect(status).toContainText('Free up storage')
  await page.evaluate(() => { window.full = false })
  await button(tool(page), 'Retry').click()
  await button(tool(page), 'Install').click()
  await expect(startButton).toBeEnabled()
  assert.equal(await page.evaluate(() => window.requests), 0)
  await page.evaluate(() => { window.deny = true })
  await startButton.click()
  await expect(status).toContainText('denied')
  await expect(body).toHaveValue('A')
  await body.fill('typed')
  await expect(body).toHaveValue('typed')
  await body.fill('A')
  await page.evaluate(() => { window.deny = false; window.delay = true })
  await button(tool(page), 'Retry').click()
  await startButton.click()
  await page.waitForFunction(() => !!window.grant)
  await expect(cancel).toBeFocused()
  await page.keyboard.press('Escape')
  await expect(button(page, 'Dictate Body')).toBeEnabled()
  await page.evaluate(() => { window.delay = false; window.grant() })
  await stopped(page)
  await start(page, 'Body')
  await expect(button(page, 'Dictate Title')).toBeDisabled()
  await button(page, 'Dictate Title').evaluate(button => button.click())
  assert.equal(await page.evaluate(() => window.requests), 3) // refused, delayed, active
  await page.evaluate(() => { window.partial('private-partial-1'); window.partial('private-partial-2') })
  await expect(tool(page)).toContainText('private-partial-2')
  await expect(tool(page)).not.toContainText('private-partial-1')
  await expect(body).toHaveValue('A')
  assert(await page.evaluate(() => !JSON.stringify(history.state).includes('private-partial')))
  await holdResult(page)
  await body.fill('B')
  await body.fill('A')
  await page.evaluate(() => window.finish('late'))
  await expect(button(page, 'Dictate Body')).toBeEnabled()
  await expect(body).toHaveValue('A')
  await expect(field(page, 'Transcript')).toHaveCount(0)
  await start(page, 'Title')
  await preview(page)
  await button(tool(page), 'Insert').click()
  await expect(status).toContainText('Shorten')
  await expect(title).toHaveValue('')
  await field(page, 'Transcript').fill('Edited\n1')
  assert.equal(requests.filter(request => request.method() !== 'GET').length, 0)
  await button(tool(page), 'Insert').click()
  await expect(title).toHaveValue('Edited 1')
  await expect(title).toBeFocused()
  assert.equal(requests.filter(request => request.method() !== 'GET').length, 0)
  await submit(page, page, 'Save', 'POST', notes, { title: 'Edited 1', body: 'A' })
  await page.goto(notes + '/1/edit')
  await expect(title).toHaveValue('Edited 1')
  await start(page, 'Body')
  // An unrelated modal makes the recorder's controls inaccessible.
  await page.evaluate(() => {
    const modal = document.createElement('dialog')
    modal.append(document.createElement('button'))
    document.body.append(modal)
    modal.showModal()
  })
  await stopped(page)
  await page.keyboard.press('Escape')
  await expect(button(page, 'Dictate Body')).toBeEnabled()
  await start(page, 'Body')
  await page.getByRole('tab', { name: 'More' }).click()
  await stopped(page)
  await page.getByRole('tab', { name: 'Content' }).click()
  await start(page, 'Body')
  await holdResult(page)
  await cancel.click()
  await start(page, 'Body')
  await page.evaluate(() => window.finish('late'))
  await expect(button(tool(page), 'Stop')).toBeVisible()
  await preview(page)
  await field(page, 'Transcript').fill('B\nD')
  await button(tool(page), 'Insert').click()
  await expect(body).toHaveValue('AB\nD')
  await submit(page, page, 'Save', 'PATCH', notes + '/1', { body: 'AB\nD' })
  await page.goto(notes + '/1/edit')
  await expect(body).toHaveValue('AB\nD')
  await page.goto(notes)
  let dialog = await openAction(page)
  await start(page, 'Body')
  await holdResult(page)
  await button(dialog, 'Close').click()
  await expect(dialog).toHaveCount(0)
  dialog = await openAction(page)
  await page.evaluate(() => window.finish('late'))
  await expect(field(dialog, 'Body')).toHaveValue('')
  await start(page, 'Body')
  await preview(page)
  await field(page, 'Transcript').fill('Single action')
  await button(tool(page), 'Insert').click()
  await expect(field(dialog, 'Body')).toHaveValue('Single action')
  await submit(page, dialog, 'Comment', 'POST', notes + '/1/actions/comment', { body: 'Single action' })
  await page.goto(notes + '/1/edit')
  await expect(body).toHaveValue('Single action')
  const other = await page.context().newPage()
  await other.goto(notes + '/create')
  await button(other, 'Dictate Body').click()
  await start(page, 'Body')
  await button(tool(other), 'Start recording').click()
  await expect(tool(other).getByRole('status')).toContainText('busy')
  assert.equal(await other.evaluate(() => window.requests), 0)
  await expect(button(tool(page), 'Stop')).toBeVisible()
  await page.evaluate(() => {
    window.addEventListener('pagehide', () => {
      sessionStorage.setItem('released', String(window.tracks.length > 0 && window.tracks.every(t => t.readyState === 'ended')))
    }, { once: true })
  })
  await page.goto(notes)
  assert.equal(await page.evaluate(() => sessionStorage.getItem('released')), 'true')
  await button(tool(other), 'Retry').click()
  await button(tool(other), 'Start recording').click()
  await expect(button(tool(other), 'Stop')).toBeVisible()
  assert.equal(await other.evaluate(() => window.requests), 1)
  await button(tool(other), 'Cancel').click()
  await stopped(other)
  await other.close()
  console.log(client, 'cross-tab microphone exclusion and reuse verified')
}

async function real({ context, page, notes, dist, engine, requests }) {
  const model = JSON.parse(readFileSync('node_modules/@gratiflow/speech/assets/manifest.json'))
  const files = model.files.map(file => '/static/speech/' + model.version + '/' + file.name)
  const scripts = readdirSync(join(dist, 'assets')).filter(file => /^(worker-|pcm\.worklet-).*\.js$/.test(file))
  assert.equal(scripts.length, 2)
  await field(page, 'Title').fill('Real')
  await button(page, 'Dictate Body').click()
  await expect(button(tool(page), 'Install')).toBeEnabled()
  assert(engine().some(request => request.url().includes('speech-engine')))
  assert(!engine().some(request => request.url().includes('/static/speech/')))
  await page.route(url => url.pathname === files[1], route => route.fulfill({ status: 503 }), { times: 1 })
  await button(tool(page), 'Install').click()
  await expect(tool(page).getByRole('status')).toContainText('Could not install')
  assert.equal(await page.evaluate(() => window.requests), 0)
  await expect(field(page, 'Title')).toHaveValue('Real')
  await button(tool(page), 'Retry').click()
  await tool(page).getByRole('combobox').selectOption('ru')
  await button(tool(page), 'Install').click()
  await expect(button(tool(page), 'Start recording')).toBeEnabled({ timeout: 60000 })
  assert.equal(await page.evaluate(() => window.requests), 0)
  const downloads = engine().map(request => new URL(request.url()).pathname).filter(path => path.startsWith('/static/speech/'))
  assert.deepEqual(downloads, [files[0], files[1], ...files.slice(1)])
  await page.evaluate(async scripts => {
    const entry = document.querySelector('script[type="module"][src*="/app.js"]').src
    const cache = await caches.open('scripts')
    await cache.addAll(scripts.map(name => new URL('./assets/' + name, entry)))
    await navigator.serviceWorker.register('/sw.js')
  }, scripts)
  await page.waitForFunction(() => !!navigator.serviceWorker.controller)
  // Load the app's Cyrillic font before the Russian preview first appears offline.
  await page.evaluate(() => document.fonts.load('16px "Inter Variable"', 'Я'))
  await context.setOffline(true)
  assert(await page.evaluate(() => fetch('/network-probe').then(() => false, () => true)))
  const from = requests.length
  await button(tool(page), 'Start recording').click()
  await expect(button(tool(page), 'Stop')).toBeVisible()
  await page.waitForTimeout(duration) // One pass through the synthetic microphone recording.
  await button(tool(page), 'Stop').click()
  const transcript = field(page, 'Transcript')
  await expect(transcript).toBeVisible({ timeout: 60000 })
  await stopped(page)
  const text = await transcript.inputValue()
  assert(/завтра|утром|позвонить/iu.test(text) && /время|встреч/iu.test(text), 'Expected both ends of the Russian fixture')
  await expect(field(page, 'Body')).toHaveValue('')
  assert(await page.evaluate(text => !JSON.stringify(history.state).includes(text), text))
  const unexpected = requests.slice(from).filter(request => request.method() !== 'GET' ||
    !scripts.some(name => new URL(request.url()).pathname.endsWith('/' + name)))
  assert.deepEqual(unexpected.map(request => [request.method(), request.resourceType(), new URL(request.url()).pathname]), [])
  await button(tool(page), 'Insert').click()
  await expect(field(page, 'Body')).toHaveValue(text)
  await context.setOffline(false)
  await submit(page, page, 'Save', 'POST', notes, { title: 'Real', body: text })
  await page.goto(notes + '/1/edit')
  await expect(field(page, 'Body')).toHaveValue(text)
  console.log(client, 'TinyASR offline microphone, request and persisted text verified')
}

try {
  await host('previous', '/office', 'previous', manual)
  await host('unregistered', '', 'missing', manual)
  await host('dist', '/office', 'disabled', manual)
  await host('tool', '', 'insertion', insertion)
  await host('dist', '/office', 'controlled', controlled)
  await host('dist', client === 'react' ? '' : '/office', 'real', real)
} finally {
  await browser.close()
}
