// Build outside the checkout, using the shipped packages and the UI's pinned peers.
import { execFileSync } from 'node:child_process'
import { cpSync, mkdtempSync, rmSync, symlinkSync, writeFileSync } from 'node:fs'
import { createRequire } from 'node:module'
import { tmpdir } from 'node:os'
import { join } from 'node:path'
import { fileURLToPath } from 'node:url'
import react from '@vitejs/plugin-react'
import vue from '@vitejs/plugin-vue'
import { build, preview } from 'vite'

const { chromium, expect } = createRequire(new URL('../../examples/starter/web/package.json', import.meta.url))('@playwright/test')
const ui = fileURLToPath(new URL('..', import.meta.url))
const work = mkdtempSync(join(tmpdir(), 'flint-renderers-'))
const root = join(work, 'app')
let browser, server
try {
  cpSync(join(ui, 'tools/renderer-host'), root, { recursive: true })
  symlinkSync(join(ui, 'node_modules'), join(work, 'node_modules'), 'dir')
  writeFileSync(join(root, 'package.json'), JSON.stringify({ private: true, type: 'module' }))
  const packages = ['react', 'vue'].map(client => join(ui, 'sdk', 'flint-' + client + '-components.tgz'))
  execFileSync(process.env.NPM || 'npm', ['install', '--offline', '--ignore-scripts', '--no-fund', '--no-audit',
    '--cache', join(work, 'npm-cache'), '--legacy-peer-deps', ...packages], { cwd: root, stdio: 'inherit' })
  writeFileSync(join(root, 'tsconfig.json'), JSON.stringify({ compilerOptions: {
    target: 'ES2022', module: 'ESNext', moduleResolution: 'bundler', jsx: 'react-jsx', strict: true, types: [],
  } }))
  execFileSync(join(ui, 'node_modules/.bin/vue-tsc'), ['--noEmit'], { cwd: root, stdio: 'inherit' })
  const input = ['react', 'vue'].map(client => {
    const file = join(root, client + '.html')
    const entry = client === 'react' ? 'react.tsx' : 'vue.ts'
    writeFileSync(file, `<!doctype html><meta charset="utf-8"><div id="root"></div><script type="module" src="./${entry}"></script>`)
    return file
  })
  const config = { root, configFile: false, logLevel: 'error' }
  await build({ ...config, plugins: [react(), vue()], build: { rolldownOptions: { input } } })
  server = await preview({ ...config, preview: { host: '127.0.0.1', port: 0 } })
  browser = await chromium.launch()
  for (const client of ['react', 'vue']) {
    const page = await browser.newPage()
    const errors = []
    page.on('pageerror', error => errors.push(error.message))
    await page.goto(`http://127.0.0.1:${server.httpServer.address().port}/${client}.html`)
    const button = name => page.getByRole('button', { name, exact: true })
    const title = page.getByRole('searchbox', { name: 'Title' })
    const urgent = page.getByRole('checkbox', { name: 'Urgent' })
    await title.press('Enter')
    await expect(title).toHaveAccessibleDescription('Enter a title')
    await expect(title).toHaveAttribute('aria-invalid', 'true')
    await title.pressSequentially('123456789')
    await expect(title).toHaveValue('12345678')
    await expect(title).toBeFocused()
    await title.press('Enter')
    await expect(page.getByText('Enter a title')).toHaveCount(0)
    await title.press('Tab')
    await expect(urgent).toBeFocused()
    await urgent.press('Space')
    await expect(urgent).toBeChecked()
    await expect(page.getByRole('cell', { name: 'Review' })).toBeVisible()
    await expect(page.getByRole('cell', { name: 'Status · Open' })).toBeVisible()
    await button('Complete task').press('Enter')
    await expect(page.getByRole('status')).toHaveText('finish:42')
    await expect(button('Complete task')).toBeFocused()
    await button('Remind').press('Space')
    await expect(page.getByRole('status')).toHaveText('remind:42')
    await expect(page).not.toHaveURL(/#task-/)
    await button('Toggle busy').click()
    for (const control of [title, urgent, button('Complete task'), button('Remind')]) await expect(control).toBeDisabled()
    await button('Toggle busy').click()
    await page.setViewportSize({ width: 400, height: 800 })
    await button('Summary').click()
    const summary = page.getByRole('list', { name: 'Tasks' })
    await expect(summary.getByText('Status · Open')).toBeVisible()
    await button('Complete task').press('Space')
    await expect(page.getByRole('status')).toHaveText('finish:42')
    await expect(page).not.toHaveURL(/#task-/)
    await summary.getByRole('listitem').press('Enter')
    await expect(page).toHaveURL(/#task-42$/)
    await button('Toggle renderers').click()
    await expect(page.getByRole('textbox', { name: 'Title' })).toHaveValue('12345678')
    await expect(urgent).toBeChecked()
    await expect(summary.getByText('Open', { exact: true })).toBeVisible()
    await expect(button('Complete task')).toHaveCount(0)
    await button('Remind').click()
    await expect(page.getByRole('status')).toHaveText('remind:42')
    await button('Table').click()
    await expect(page.getByRole('cell', { name: 'Open', exact: true })).toBeVisible()
    await button('Finish').press('Enter')
    await expect(page.getByRole('status')).toHaveText('finish:42')
    expect(errors).toEqual([])
    await page.close()
    console.log('PASS installed renderer host', client)
  }
} finally {
  await browser?.close()
  await server?.close()
  rmSync(work, { recursive: true, force: true })
}
