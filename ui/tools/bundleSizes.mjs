import assert from 'node:assert/strict'
import { createHash } from 'node:crypto'
import { readdirSync, readFileSync } from 'node:fs'
import { basename, dirname, join, resolve } from 'node:path'
import { fileURLToPath } from 'node:url'
import { gzipSync } from 'node:zlib'
import ts from 'typescript'

const pages = { login: 'GuestPage', dashboard: 'DashboardPage', list: 'IndexPage', form: 'FormPage', monitor: 'monitors' }

// Gzip each HTTP response independently. Keep the existing raw JS caps.
function budget(initial, css, rows) {
  return Object.fromEntries(Object.entries(rows).map(([route, [js, lazy, total]]) =>
    [route, { js, initial, lazy, css, total }]))
}

const limits = {
  // Raw JS, additional gzipped JS, total gzipped JS + CSS, all in bytes.
  react: budget(121_000, 49_000, {
    entry: [405_000, 0, 169_000],
    login: [405_000, 3_500, 172_000],
    dashboard: [570_000, 63_000, 231_000],
    list: [850_000, 155_000, 323_000],
    form: [775_000, 143_000, 311_000],
    monitor: [705_000, 114_000, 282_000],
    all: [1_940_000, 491_000, 660_000],
  }),
  vue: budget(83_000, 49_000, {
    entry: [405_000, 0, 131_000],
    login: [405_000, 4_000, 134_000],
    dashboard: [450_000, 69_000, 199_000],
    list: [780_000, 167_000, 298_000],
    form: [665_000, 147_000, 277_000],
    monitor: [590_000, 121_000, 251_000],
    all: [1_970_000, 544_000, 675_000],
  }),
}

export function readBundles(directory) {
  const { assetHashes } = JSON.parse(readFileSync(join(directory, 'flint-manifest.json'), 'utf8'))
  const files = new Map()
  const pending = new Set(Object.keys(assetHashes).filter(name => /\.(css|js)$/.test(name)))
  for (const name of readdirSync(directory, { recursive: true })) {
    if (!/\.(css|js)$/.test(name)) continue
    const key = name.replaceAll('\\', '/')
    assert.ok(pending.delete(key), 'Unlisted asset ' + key)
    const source = readFileSync(join(directory, name))
    assert.equal(createHash('sha256').update(source).digest('hex'), assetHashes[key], 'Changed asset ' + key)
    files.set(name, source.toString('utf8'))
  }
  assert.equal(pending.size, 0, 'Missing assets ' + [...pending].join(', '))
  return files
}

export function measureBundles(files) {
  const chunks = new Map()
  let css = 0
  for (const [name, source] of files) {
    assert.ok(source.length, 'Empty asset ' + name)
    const gzip = gzipSync(source, { level: 9 }).length
    if (name.endsWith('.css')) {
      css += gzip
      continue
    }
    const imports = []
    const file = ts.createSourceFile(name, source, ts.ScriptTarget.Latest, false, ts.ScriptKind.JS)
    for (const statement of file.statements) {
      if (!ts.isImportDeclaration(statement) && !ts.isExportDeclaration(statement)) continue
      const specifier = statement.moduleSpecifier
      if (!specifier) continue
      assert.ok(ts.isStringLiteral(specifier) && specifier.text.startsWith('.'), 'Unexpected import in ' + name)
      imports.push(join(dirname(name), specifier.text))
    }
    chunks.set(name, { imports, js: Buffer.byteLength(source), gzip })
  }
  assert.ok(files.has('style.css'), 'Expected global style.css')
  const names = [...chunks.keys()]
  function chunk(prefix) {
    const matches = names.filter(name => basename(name).startsWith(prefix + '-'))
    assert.equal(matches.length, 1, 'Expected one ' + prefix + ' chunk')
    return matches[0]
  }
  const sum = (names, key) => [...names].reduce((n, name) => n + chunks.get(name)[key], 0)
  function closure(roots, guest = false) {
    const seen = new Set(roots)
    for (const name of seen) {
      assert.doesNotMatch(basename(name), /^(richtext-tiptap|tus-upload|markdown-editor|code-editor)-/)
      if (guest) assert.doesNotMatch(basename(name), /^(flint-core|IndexPage|ResourceIndex)-/)
      const node = chunks.get(name)
      assert.ok(node, 'Missing static dependency ' + name)
      for (const dependency of node.imports) seen.add(dependency)
    }
    return seen
  }
  const entry = closure(['app.js'], true)
  const initial = sum(entry, 'gzip')
  function measure(assets) {
    const lazy = sum(assets, 'gzip') - initial
    return { js: sum(assets, 'js'), initial, lazy, css, total: initial + lazy + css }
  }
  const routes = { entry: measure(entry) }
  for (const [route, page] of Object.entries(pages)) {
    const guest = route === 'login'
    // The resolver requests flint-core with every authenticated page.
    const roots = guest ? [chunk(page)] : [chunk('flint-core'), chunk(page)]
    routes[route] = measure(closure([...entry, ...roots], guest))
  }
  return { ...routes, all: measure(names) }
}

export function enforceBudgets(measured, budgets) {
  for (const [route, limits] of Object.entries(budgets)) {
    for (const [field, limit] of Object.entries(limits)) {
      const size = measured[route]?.[field]
      assert.ok(Number.isSafeInteger(size) && size >= 0 && size <= limit, route + ' ' + field + ' bytes ' + size + ', limit ' + limit)
    }
  }
}

export function checkBundleSizes(directory) {
  const { client } = JSON.parse(readFileSync(join(directory, 'flint-manifest.json'), 'utf8'))
  assert.ok(client === 'react' || client === 'vue')
  const measured = measureBundles(readBundles(directory))
  enforceBudgets(measured, limits[client])
  return measured
}

if (process.argv[1] && resolve(process.argv[1]) === fileURLToPath(import.meta.url)) {
  console.table(checkBundleSizes(resolve(process.argv[2] ?? 'dist')))
}
