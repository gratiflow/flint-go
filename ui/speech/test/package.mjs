import assert from 'node:assert/strict'
import { execFileSync } from 'node:child_process'
import { copyFileSync, mkdtempSync, readdirSync, readFileSync, rmSync, writeFileSync } from 'node:fs'
import { tmpdir } from 'node:os'
import { join } from 'node:path'

const consumer = mkdtempSync(join(tmpdir(), 'flint-speech-'))
try {
  const pkg = JSON.parse(readFileSync('package.json', 'utf8'))
  const [pack] = JSON.parse(execFileSync('npm', [
    'pack', '--ignore-scripts', '--json', '--pack-destination', consumer,
  ], { encoding: 'utf8' }))
  const files = pack.files.map(file => file.path)
  const expected = readdirSync('src').flatMap(source => {
    const path = 'dist/' + source.replace(/\.tsx?$/, '')
    return [path + '.js', path + '.d.ts']
  })
  assert.deepEqual(files.sort(), [...expected, 'LICENSE', 'README.md', 'package.json'].sort())
  for (const entry of Object.values(pkg.exports)) {
    for (const path of Object.values(entry)) assert.ok(files.includes(path.slice(2)), path)
  }

  writeFileSync(join(consumer, 'package.json'), JSON.stringify({
    private: true, type: 'module', dependencies: { ...pkg.devDependencies, [pkg.name]: 'file:' + pack.filename },
  }))
  const run = { cwd: consumer, stdio: 'inherit' }
  execFileSync('npm', ['install', '--prefer-offline', '--ignore-scripts', '--no-fund', '--no-audit'], run)
  copyFileSync(new URL('./consumer.mjs', import.meta.url), join(consumer, 'consumer.mjs'))
  execFileSync(process.execPath, ['consumer.mjs'], run)
} finally {
  rmSync(consumer, { recursive: true, force: true })
}
