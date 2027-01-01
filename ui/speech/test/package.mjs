import assert from 'node:assert/strict'
import { execFileSync } from 'node:child_process'
import { createHash } from 'node:crypto'
import { copyFileSync, mkdtempSync, readdirSync, readFileSync, realpathSync, rmSync, writeFileSync } from 'node:fs'
import { tmpdir } from 'node:os'
import { join } from 'node:path'

const root = join(import.meta.dirname, '..')
const sdk = join(root, '..', 'sdk')
const json = path => JSON.parse(readFileSync(path, 'utf8'))
const integrity = data => 'sha512-' + createHash('sha512').update(data).digest('base64')
const { scripts, devDependencies, ...base } = json(join(root, 'package.json'))
const override = process.env.FLINT_SDK_VERSION?.trim().replace(/^v/, '')
const published = { ...base, version: override || base.version }
assert.equal(published.name, '@gratiflow/flint-speech')
assert.deepEqual(published.publishConfig, { access: 'public' })

// Validate the exact release archive, including duplicate or unexpected entries.
const archive = readFileSync(join(sdk, 'flint-speech.tgz'))
const files = readdirSync(join(root, 'src')).flatMap(source => {
  const path = 'dist/' + source.replace(/\.tsx?$/, '')
  return [path + '.js', path + '.d.ts']
})
files.push('LICENSE', 'README.md')
const entries = execFileSync('tar', ['-tzf', '-'], { input: archive, encoding: 'utf8' }).trimEnd().split('\n')
assert.deepEqual(entries.sort(), [...files, 'package.json'].map(path => 'package/' + path).sort())
for (const entry of Object.values(published.exports)) {
  for (const path of Object.values(entry)) assert.ok(files.includes(path.slice(2)), path)
}

// Both the clean consumer and the browser fixture install this same tarball.
function verifyInstall(directory, browserClient) {
  const lock = json(join(root, 'package-lock.json')).packages
  const installed = json(join(directory, 'package-lock.json')).packages
  function verify(name, hash, version) {
    const key = 'node_modules/' + name
    assert.deepEqual(Object.keys(installed).filter(path => path.endsWith(key)), [key])
    assert.equal(realpathSync(join(directory, key)), join(realpathSync(directory), key))
    assert.equal(installed[key].integrity, hash, name + ' integrity')
    if (version) assert.equal(installed[key].version, version, name + ' version')
  }
  verify(published.name, integrity(archive), published.version)
  verify('@gratiflow/speech', lock['node_modules/@gratiflow/speech'].integrity, '0.2.0')
  for (const client of browserClient ? [browserClient] : ['react', 'vue']) {
    const name = '@gratiflow/flint-' + client
    if (browserClient) verify(name, integrity(readFileSync(join(sdk, 'flint-' + client + '.tgz'))))
    else verify(name, lock['node_modules/' + name].integrity, devDependencies[name])
  }

  const adapter = join(directory, 'node_modules', published.name)
  assert.deepEqual(json(join(adapter, 'package.json')), published)
  for (const file of files) {
    assert.ok(readFileSync(join(adapter, file)).equals(readFileSync(join(root, file))), file)
  }
  console.log(published.name, published.version, integrity(archive), browserClient || 'installed consumer')
}

if (process.argv.length > 2) {
  assert.equal(process.argv[2], '--installed-client')
  assert.match(process.argv[3], /^(react|vue)$/)
  verifyInstall(process.cwd(), process.argv[3])
} else {
  const consumer = mkdtempSync(join(tmpdir(), 'flint-speech-'))
  try {
    writeFileSync(join(consumer, 'flint-speech.tgz'), archive)
    writeFileSync(join(consumer, 'package.json'), JSON.stringify({
      private: true, type: 'module', dependencies: { ...devDependencies, [published.name]: 'file:flint-speech.tgz' },
    }))
    const run = { cwd: consumer, stdio: 'inherit' }
    execFileSync('npm', ['install', '--prefer-offline', '--ignore-scripts', '--no-fund', '--no-audit'], run)
    verifyInstall(consumer)
    copyFileSync(new URL('./consumer.mjs', import.meta.url), join(consumer, 'consumer.mjs'))
    execFileSync(process.execPath, ['consumer.mjs'], run)
  } finally {
    rmSync(consumer, { recursive: true, force: true })
  }
}
