import assert from 'node:assert/strict'
import { createRequire } from 'node:module'
import { fileURLToPath } from 'node:url'
import vue from '@vitejs/plugin-vue'
import { createServer } from 'vite'

const { chromium, expect } = createRequire(new URL('../../examples/starter/web/package.json', import.meta.url))('@playwright/test')
const server = await createServer({
  root: fileURLToPath(new URL('..', import.meta.url)),
  configFile: false,
  plugins: [vue()],
  server: { host: '127.0.0.1', port: 0, hmr: false },
})
let browser
try {
  await server.listen()
  browser = await chromium.launch()
  const { port } = server.httpServer.address()
  for (const client of ['react', 'vue']) {
    const page = await browser.newPage()
    const errors = []
    page.on('pageerror', error => errors.push(error.message))
    await page.goto(`http://127.0.0.1:${port}/testdata/panel-request/?${client}`)
    await page.waitForFunction(() => window.request, null, { timeout: 8000 })
    await page.evaluate(() => {
      // Let the test decide when a cancelled transport finishes, even out of order.
      window.calls = []
      window.now = 100
      window.fetch = (_, { signal }) => new Promise((resolve, reject) => {
        window.calls.push({ signal, reply: (data, status = 200) => resolve(Response.json(data, { status })), reject })
      })
      window.start = () => {
        const control = new AbortController()
        const result = window.request.execute('/testdata/result', { signal: control.signal })
        return { control, result }
      }
    })
    const state = () => page.evaluate(() => {
      const { loading, data, status, error, outcome, lastSuccessAt, stale, unavailable, empty } = window.request
      return { loading, data, status, error, outcome, lastSuccessAt, stale, unavailable, empty }
    })
    const idle = {
      loading: false, data: undefined, status: undefined, error: '', outcome: undefined,
      lastSuccessAt: undefined, stale: false, unavailable: false, empty: false,
    }
    const loading = { ...idle, loading: true }
    const current = { ...idle, data: 'current', status: 200, outcome: 'ok', lastSuccessAt: 100 }
    await page.evaluate(() => { window.first = window.start() })
    await expect.poll(state).toEqual(loading)
    await page.evaluate(() => window.first.control.abort())
    await expect.poll(state).toEqual(idle)
    assert.equal(await page.evaluate(async () => {
      window.calls[0].reject(window.calls[0].signal.reason)
      return window.first.result
    }), undefined)

    await page.evaluate(() => {
      window.old = window.start()
      window.latest = window.start()
      window.old.control.abort()
      window.calls[1].reply('stale')
      return window.old.result
    })
    await expect.poll(state).toEqual(loading)
    assert.equal(await page.evaluate(() => window.calls[1].signal.aborted), true)
    await page.evaluate(() => {
      window.calls[2].reply('current')
      return window.latest.result.then(() => {})
    })
    await expect.poll(state).toEqual(current)
    await page.evaluate(() => window.request.execute('/testdata/result', { signal: AbortSignal.abort() }))
    assert.equal(await page.evaluate(() => window.calls.length), 3)
    await expect.poll(state).toEqual(current)

    const read = (data, status = 200) => page.evaluate(async ({ data, status }) => {
      window.now += 10
      const { result } = window.start()
      window.calls.at(-1).reply(data, status)
      await result
    }, { data, status })
    await read({ message: 'Unavailable' }, 503)
    await expect.poll(state).toEqual({
      ...current, status: 503, outcome: 'unknown', error: 'Request failed with status 503', stale: true, unavailable: true,
    })
    await read({ message: 'Access denied' }, 403)
    await expect.poll(state).toEqual({
      ...idle, status: 403, outcome: 'denied', error: 'Request failed with status 403', unavailable: true,
    })
    await read(0)
    await expect.poll(state).toEqual({ ...current, data: 0, lastSuccessAt: 130 })
    await read([])
    await expect.poll(state).toEqual({ ...current, data: [], empty: true, lastSuccessAt: 140 })
    await page.evaluate(() => window.request.setScope('another-record'))
    await expect.poll(state).toEqual(idle)

    await read('before reset')
    await expect.poll(state).toEqual({ ...current, data: 'before reset', lastSuccessAt: 150 })
    assert.equal(await page.evaluate(() => {
      const { result } = window.start()
      window.request.reset()
      window.calls.at(-1).reply('discarded')
      return result
    }), undefined)
    assert.equal(await page.evaluate(() => window.calls.at(-1).signal.aborted), true)
    await expect.poll(state).toEqual(idle)
    assert.equal(await page.evaluate(() => {
      const { result } = window.start()
      window.unmount()
      window.calls.at(-1).reply('late')
      return result
    }), undefined)
    assert.equal(await page.evaluate(() => window.calls.at(-1).signal.aborted), true)
    assert.deepEqual(errors, [])
    await page.close()
    console.log(`${client}: usePanelRequest cancellation, replacement, freshness and scope checks passed`)
  }
} finally {
  await browser?.close()
  await server.close()
}
