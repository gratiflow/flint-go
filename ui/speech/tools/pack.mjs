import { execFile } from 'node:child_process'
import { copyFile, mkdir, mkdtemp, readFile, rm, writeFile } from 'node:fs/promises'
import { tmpdir } from 'node:os'
import { join } from 'node:path'
import { fileURLToPath } from 'node:url'
import { promisify } from 'node:util'

const execFileAsync = promisify(execFile)
const speechRoot = fileURLToPath(new URL('..', import.meta.url))
const uiRoot = fileURLToPath(new URL('../..', import.meta.url))
const pkgDir = join(uiRoot, 'packages', 'flint-speech')
const sdkOutput = join(uiRoot, 'sdk')

const source = JSON.parse(await readFile(join(speechRoot, 'package.json'), 'utf8'))
const override = process.env.FLINT_SDK_VERSION?.trim().replace(/^v/, '')
const published = {
  name: source.name,
  version: override || source.version,
  description: source.description,
  license: source.license,
  repository: source.repository,
  homepage: source.homepage,
  publishConfig: source.publishConfig,
  type: source.type,
  sideEffects: source.sideEffects,
  files: source.files,
  exports: source.exports,
  dependencies: source.dependencies,
  peerDependencies: source.peerDependencies,
  peerDependenciesMeta: source.peerDependenciesMeta,
}

await rm(pkgDir, { recursive: true, force: true })
await mkdir(pkgDir, { recursive: true })
await mkdir(sdkOutput, { recursive: true })

const tsc = join(speechRoot, 'node_modules', 'typescript', 'bin', 'tsc')
await execFileAsync(process.execPath, [tsc, '-p', join(speechRoot, 'tsconfig.json'), '--outDir', join(pkgDir, 'dist')], {
  cwd: speechRoot,
  encoding: 'utf8',
})

await copyFile(join(speechRoot, 'LICENSE'), join(pkgDir, 'LICENSE'))
await copyFile(join(speechRoot, 'README.md'), join(pkgDir, 'README.md'))
await writeFile(join(pkgDir, 'package.json'), JSON.stringify(published, null, 2) + '\n')

const cacheDir = await mkdtemp(join(tmpdir(), 'flint-speech-pack-'))
try {
  const { stdout } = await execFileAsync('npm', ['pack', '--json', '--ignore-scripts', '--cache', cacheDir], {
    cwd: pkgDir,
    encoding: 'utf8',
  })
  const [{ filename }] = JSON.parse(stdout)
  const archive = join(pkgDir, filename)
  await copyFile(archive, join(sdkOutput, 'flint-speech.tgz'))
  await rm(archive, { force: true })
} finally {
  await rm(cacheDir, { recursive: true, force: true })
}
