import assert from 'node:assert/strict'
import { createHash } from 'node:crypto'
import { mkdirSync, mkdtempSync, rmSync, writeFileSync } from 'node:fs'
import { tmpdir } from 'node:os'
import { join } from 'node:path'
import test from 'node:test'
import { gzipSync } from 'node:zlib'
import { readBundles, measureBundles, enforceBudgets } from './bundleSizes.mjs'

const bytes = (s: string) => gzipSync(s, { level: 9 }).length
function fixture() {
  const files = new Map([
    ['app.js', 'import "./assets/vendor-x.js"; import("./assets/optional-x.js")'],
    ['assets/vendor-x.js', 'export const id = "✓"'],
    ['assets/optional-x.js', 'export const optional = 7'],
    ['style.css', 'p { color: red }'],
    ['assets/flint-core-x.js', 'export * from "./vendor-x.js"'],
    ['assets/GuestPage-x.js', 'import "./vendor-x.js"'],
  ])
  for (const page of ['DashboardPage', 'IndexPage', 'FormPage', 'monitors']) {
    files.set('assets/' + page + '-x.js', 'import "./flint-core-x.js"; export const page = "' + page + '"')
  }
  return files
}

test('an optional chunk cannot disappear or change between the build and measurement', t => {
  const dir = mkdtempSync(join(tmpdir(), 'flint-budget-'))
  t.after(() => rmSync(dir, { recursive: true, force: true }))
  mkdirSync(join(dir, 'assets'))
  const files = fixture()
  const assetHashes: Record<string, string> = {}
  for (const [file, text] of files) {
    assetHashes[file] = createHash('sha256').update(text).digest('hex')
    if (!file.includes('optional')) writeFileSync(join(dir, file), text)
  }
  writeFileSync(join(dir, 'flint-manifest.json'), JSON.stringify({ client: 'vue', assetHashes }))
  assert.throws(() => readBundles(dir), /optional-x/)
  const lazy = 'assets/optional-x.js'
  writeFileSync(join(dir, lazy), 'export {}')
  assert.throws(() => readBundles(dir), /optional-x/)
  writeFileSync(join(dir, lazy), files.get(lazy)!)
  assert.deepEqual(readBundles(dir), files)
  writeFileSync(join(dir, 'stale.css'), 'body {}')
  assert.throws(() => readBundles(dir), /stale.css/)
})

test('gzip counts each response once, including global CSS and optional chunks separately', () => {
  const files = fixture()
  const measures = measureBundles(files)
  const entry = bytes(files.get('app.js')!) + bytes(files.get('assets/vendor-x.js')!)
  const css = bytes(files.get('style.css')!)
  assert.equal(measures.entry.initial, entry)
  assert.equal(measures.entry.lazy, 0)
  assert.equal(measures.entry.js, Buffer.byteLength(files.get('app.js')! + files.get('assets/vendor-x.js')!))
  for (const [route, page] of Object.entries({
    login: 'GuestPage', dashboard: 'DashboardPage', list: 'IndexPage', form: 'FormPage', monitor: 'monitors',
  })) {
    const lazy = bytes(files.get('assets/' + page + '-x.js')!) + (route === 'login' ? 0 : bytes(files.get('assets/flint-core-x.js')!))
    const row = measures[route]
    assert.equal(row.initial, entry)
    assert.equal(row.lazy, lazy)
    assert.equal(row.css, css)
    assert.equal(row.total, entry + lazy + css)
  }
  assert.equal(measures.all.total, [...files.values()].reduce((sum, source) => sum + bytes(source), 0))
  assert.equal(measures.all.lazy, measures.all.total - entry - css)
})

test('incomplete graphs, ambiguous pages and forbidden eager imports fail closed', () => {
  for (const name of ['app.js', 'style.css', 'assets/vendor-x.js', 'assets/monitors-x.js']) {
    const files = fixture()
    files.delete(name)
    assert.throws(() => measureBundles(files))
  }
  for (const [name, source] of [
    ['assets/monitors-copy.js', 'export {}'], ['assets/GuestPage-x.js', 'import "./flint-core-x.js"'],
    ['app.js', 'import "./assets/tus-upload-x.js"'], ['app.js', 'export * from "./absent.js"'],
  ]) {
    const files = fixture()
    files.set('assets/tus-upload-x.js', 'export {}')
    files.set(name, source)
    assert.throws(() => measureBundles(files))
  }
})

test('every route and the complete distribution enforce independent inclusive limits', () => {
  const measured = measureBundles(fixture())
  enforceBudgets(measured, measured)
  for (const route of Object.keys(measured)) {
    for (const field of ['js', 'initial', 'lazy', 'css', 'total']) {
      const row = measured[route]
      assert.throws(() => enforceBudgets({ ...measured, [route]: { ...row, [field]: row[field] + 1 } }, measured),
        new RegExp(route + ' ' + field))
    }
    const partial = { ...measured }
    delete partial[route]
    assert.throws(() => enforceBudgets(partial, measured))
  }
})
