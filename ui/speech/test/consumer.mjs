// Runs in a clean temporary app with only the tarball and published npm dependencies.
import assert from 'node:assert/strict'
import { execFileSync } from 'node:child_process'
import { writeFileSync } from 'node:fs'
import { resolve } from 'node:path'
import { build } from 'vite'
import { speechExtension, withSpeech } from '@gratiflow/flint-speech/build'

for (const client of ['react', 'vue']) {
  writeFileSync('app.ts', `import { mountFlint } from '@gratiflow/flint-${client}'
void mountFlint()`)
  writeFileSync('Dictation.ts', `import { createDictation } from '@gratiflow/flint-speech/${client}'
export default createDictation({ baseURL: '/static/speech', cachePrefix: 'shop-speech:', languages: ['en', 'ru'] })`)
  writeFileSync('config.ts', `import { flintBuild } from '@gratiflow/flint-${client}/build'
import { speechExtension, withSpeech } from '@gratiflow/flint-speech/build'
export default withSpeech(await flintBuild('${client}', { extensions: [speechExtension('/app/Dictation.ts')] }))`)
  execFileSync(process.execPath, ['node_modules/typescript/bin/tsc', '--strict', '--skipLibCheck',
    '--module', 'NodeNext', '--target', 'ES2022', '--noEmit', 'app.ts', 'Dictation.ts', 'config.ts'], { stdio: 'inherit' })

  const { flintBuild } = await import('@gratiflow/flint-' + client + '/build')
  for (const enabled of [false, true]) {
    const extension = speechExtension(resolve('Dictation.ts'))
    const config = await flintBuild(client, { extensions: enabled ? [extension] : [] })
    if (enabled) withSpeech(config)
    config.build.write = false
    const { output } = await build({ ...config, configFile: false, logLevel: 'error' })
    const files = new Map(output.map(file => [file.fileName, file]))
    const manifest = JSON.parse(files.get('flint-manifest.json').source)
    const slot = 'flint.text-tool.dictation'
    assert.equal(manifest.slots.includes(slot), enabled)
    assert.equal(manifest.owners?.slots?.[slot], enabled ? extension.id : undefined)

    const initial = new Set()
    function visit(name) {
      if (initial.has(name)) return
      initial.add(name)
      const chunk = files.get(name)
      assert.equal(chunk.type, 'chunk')
      for (const dependency of chunk.imports) visit(dependency)
    }
    visit('app.js')
    const engine = output.filter(file => file.type === 'chunk' &&
      Object.keys(file.modules).some(path => path.includes('/@gratiflow/speech/')))
    assert.equal(engine.length, enabled ? 1 : 0)
    for (const file of engine) {
      assert.match(file.fileName, /\/speech-engine-/)
      assert.ok(!initial.has(file.fileName), 'Speech leaked into the initial client')
      const modules = Object.keys(file.modules)
      for (const path of ['core/session.js', 'drivers/tinyasr/driver.js', 'capture.js']) {
        assert.ok(modules.some(name => name.endsWith('/' + path)), path)
      }
    }
    for (const pattern of [/\/worker-/, /\/pcm\.worklet-/]) {
      assert.equal(output.some(file => pattern.test(file.fileName)), enabled, String(pattern))
    }
    console.log(client, enabled ? 'lazy engine and both audio assets verified' : 'no engine or audio assets')
  }
}
