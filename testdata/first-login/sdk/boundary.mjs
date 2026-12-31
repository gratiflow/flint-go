// Run in the disposable client, with its installed TypeScript and actual Vite config.
import assert from 'node:assert/strict'
import { readdirSync, readFileSync, realpathSync } from 'node:fs'
import { join, resolve, sep } from 'node:path'
import ts from 'typescript'
import { createBuilder, createIdResolver } from 'vite'

const client = process.argv[2]
const sdk = '@gratiflow/flint-' + client
const root = resolve('node_modules', sdk)
const read = file => readFileSync(file, 'utf8')
const metadata = JSON.parse(read(resolve(root, 'package.json')))
const extension = client === 'vue' ? 'vue' : 'tsx'
const analytics = join('pages', 'Analytics.' + extension)
const orderDesk = join('pages', 'OrderDesk.' + extension)
const override = 'ResourceIndex.' + extension
const layout = 'OrdersLayout.' + extension
const layoutImport = client === 'vue' ? './OrdersLayout.vue' : './OrdersLayout'
const expected = new Map([
  [sdk, resolve(root, metadata.exports['.'].import)],
  [sdk + '/datagrid', resolve(root, metadata.exports['./datagrid'].import)],
  [layoutImport, resolve(layout)],
  ['../desk', resolve('desk.ts')],
])
if (client === 'vue') expected.set('../ProcessingCards.vue', resolve('ProcessingCards.vue'))
const build = sdk + '/build'

function* sources(directory = '.') {
  for (const entry of readdirSync(directory, { withFileTypes: true })) {
    const file = join(directory, entry.name)
    if (['node_modules', 'dist', 'boundary.mjs'].includes(file)) continue
    assert.ok(!entry.isSymbolicLink(), 'Linked application source: ' + file)
    if (entry.isDirectory()) yield* sources(file)
    else if (/\.(?:[cm]?[jt]sx?|vue)$/.test(file)) yield file
  }
}

// These small fixtures have a closed set of imports. Even a re-export or a
// helper outside pages/ must obey it. Do not rely on npm exports alone:
// relative paths into node_modules bypass that check.
function imports(source, config = false) {
  assert.doesNotMatch(source, /\b(?:document|window|globalThis|addEventListener|dispatchEvent|querySelector|fetch|XMLHttpRequest|require|eval)\b|\bflint:|data-flint-|\bimport\s*[.(]/)
  const info = ts.preProcessFile(source, true, true)
  assert.equal(info.referencedFiles.length + info.typeReferenceDirectives.length, 0)
  return info.importedFiles.map(({ fileName }) => {
    const allowed = config ? fileName === 'vite' || fileName === build : expected.has(fileName) || fileName === client
    assert.ok(allowed, 'Non-public import: ' + fileName)
    return fileName
  })
}

function scan(readSource) {
  return new Map([...sources()].map(file => [file, imports(readSource(file), file === 'vite.config.ts')]))
}

const privateModule = sdk + '/shared/editorGuard.js'
assert.throws(() => import.meta.resolve(privateModule), { code: 'ERR_PACKAGE_PATH_NOT_EXPORTED' })
for (const path of [privateModule, '../node_modules/' + privateModule, '#private', '/ui/src/shared/editorGuard.ts']) {
  assert.throws(() => imports('export * from ' + JSON.stringify(path)), /Non-public import/)
}
for (const snippet of ['document.querySelector("meta")', 'window.addEventListener("flint:history-revalidate", f)',
  'import(variable)', 'require(variable)']) assert.throws(() => imports(snippet))

function checkSources(files) {
  for (const file of ['app.ts', 'vite.config.ts', 'desk.ts', override, layout, orderDesk, analytics, join('pages', 'Desk.' + extension)]) {
    assert.ok(files.has(file), 'Missing application source: ' + file)
  }
  assert.ok(files.get(override).includes(layoutImport))
}
const files = scan(read)
checkSources(files)
for (const missing of [override, layout, orderDesk]) {
  const partial = new Map(files)
  partial.delete(missing)
  assert.throws(() => checkSources(partial), /Missing application source/)
}
const privateList = sdk + '/shared/list.js'
assert.throws(() => import.meta.resolve(privateList), { code: 'ERR_PACKAGE_PATH_NOT_EXPORTED' })
for (const path of [privateList, './node_modules/' + privateList]) {
  assert.throws(() => scan(file => file === layout
    ? `import "${path}"\n${read(file)}` : read(file)), /Non-public import/)
}
// Exercise the real discovery path without modifying the frozen Analytics page.
assert.throws(() => scan(file => file === analytics
  ? `import "../node_modules/${privateModule}"\n${read(file)}` : read(file)), /Non-public import/)

assert.ok(read('vite.config.ts').includes(`'Flint/Resources/Index': './${override}'`))
const builder = await createBuilder({}, null)
const environment = builder.environments.client
const resolveId = createIdResolver(environment.config)
const indexTarget = await resolveId(environment, './' + override, resolve('vite.config.ts'))
assert.ok(indexTarget, 'Missing resource page override')
assert.equal(realpathSync(indexTarget), resolve(override))
const { compilerOptions } = JSON.parse(read('tsconfig.json'))
assert.ok(!compilerOptions.paths && !compilerOptions.baseUrl)
const seen = new Set()
for (const [file, specifiers] of files) {
  assert.equal(realpathSync(file), resolve(file))
  for (const specifier of specifiers) {
    const target = await resolveId(environment, specifier, resolve(file))
    assert.ok(target, 'Missing import ' + specifier)
    const actual = realpathSync(target)
    if (specifier === client || specifier === 'vite') assert.ok(actual.startsWith(resolve('node_modules', specifier) + sep))
    else if (specifier === build) assert.equal(actual, resolve(root, metadata.exports['./build'].import))
    else assert.equal(actual, expected.get(specifier), 'Unexpected Vite target for ' + specifier)
    seen.add(specifier)
  }
}
assert.deepEqual(seen, new Set([...expected.keys(), client, 'vite', build]))
