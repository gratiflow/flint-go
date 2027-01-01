// A second Node reporter for the same test run. Isolated files have a final
// summary each. The single-process fast suite only reports one global summary.
import { relative } from 'node:path'

export default async function* (events) {
  const shared = process.execArgv.includes('--test-isolation=none')
  const files = new Map()
  for await (const { type, data } of events) {
    if (shared && type === 'test:pass' && data.details.type === 'test') {
      files.set(data.file, (files.get(data.file) ?? 0) + 1)
    }
    if (type !== 'test:summary') continue
    if (data.file) {
      files.set(data.file, files.has(data.file) || !data.success ? 0 : data.counts.passed)
    } else {
      const counts = [...files].map(([file, n]) => [relative(process.cwd(), file), n])
      yield 'Flint UI files ' + JSON.stringify(counts) + '\n'
    }
  }
}
