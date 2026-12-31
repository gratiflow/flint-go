import { messages } from './messages.js'

/** component is an absolute path or a package specifier exporting a configured slot. */
export function speechExtension(component: string) {
  return {
    id: '@gratiflow/flint-speech',
    slots: { 'flint.text-tool.dictation': component },
    messages,
  }
}

/** Apply to the resolved Flint Vite configuration before adding other customizations. */
export function withSpeech<T extends { build?: unknown }>(config: T): T {
  type Group = { name?: string; test?: RegExp; priority?: number }
  const build = config.build as {
    rolldownOptions?: { output?: { codeSplitting?: { groups?: Group[] } } }
  } | undefined
  const groups = build?.rolldownOptions?.output?.codeSplitting?.groups
  if (!Array.isArray(groups) || !groups.some(group => group.name === 'vendor')) {
    throw new Error('withSpeech requires the grouped output returned by await flintBuild().')
  }
  if (!groups.some(group => group.name === 'speech-engine')) {
    // The regular vendor group is statically imported even for dynamic dependencies.
    groups.unshift({ name: 'speech-engine', test: /node_modules[\\/]@gratiflow[\\/]speech[\\/]/, priority: 41 })
  }
  return config
}
