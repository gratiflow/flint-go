# @gratiflow/flint-speech

Optional on-device dictation for a custom Flint React or Vue panel. The panel SDK must support the `TextToolProps` slot. Older clients ignore the field marker. The prebuilt Flint clients and standalone form components do not include this adapter.

## Install in the panel client

Use `@gratiflow/flint-react` or `@gratiflow/flint-vue` version `1.0.0-rc.5` or later in the 1.x series. The adapter installs `@gratiflow/speech@0.2.0` automatically.

```sh
npm install --save-exact @gratiflow/flint-speech@1.0.0-rc.5
npx --no-install gratiflow-speech-prepare ./static/speech
```

To test a source checkout with Node.js 24 and npm 11, run `npm ci && npm run check` in `ui/speech`. Install the verified archive at `ui/sdk/flint-speech.tgz` in your panel client.

Serve the prepared directory, including its license notices, at `/static/speech/`. Keep the version directory intact. The three TinyASR model files total 36,223,773 bytes. Serve the `.gz` files without a `Content-Encoding: gzip` header and exclude model files from preloading.

## Register the slot

Create `Dictation.ts` beside the Vite config. For Vue, change the import suffix from `/react` to `/vue`. Call the factory once per panel so its fields share a single microphone controller.

```ts
import { createDictation } from '@gratiflow/flint-speech/react'

export default createDictation({
  baseURL: '/static/speech',
  cachePrefix: 'shop-speech:',
  languages: ['en', 'ru', 'uk'],
})
```

Use a URL independent of the current form route, without a model version. Give each application on the origin its own Cache Storage prefix ending with one colon. Omit `languages` to allow every language supported by the model. The adapter tries the field locale, then the panel language. Otherwise the user chooses a language before recording.

Add the extension to your existing `vite.config.ts` and wrap the resolved Flint config. For Vue, use `@gratiflow/flint-vue/build` and `flintBuild('vue', …)`.

```ts
import { fileURLToPath } from 'node:url'
import { defineConfig } from 'vite'
import { flintBuild } from '@gratiflow/flint-react/build'
import { speechExtension, withSpeech } from '@gratiflow/flint-speech/build'

const component = fileURLToPath(new URL('./Dictation.ts', import.meta.url))
export default defineConfig(async () => withSpeech(await flintBuild('react', {
  extensions: [speechExtension(component)],
})))
```

`speechExtension` registers `flint.text-tool.dictation` and the English and Russian `dictation.*` messages. For example, use the usual Flint `overrides.messages` option to change `dictation.start`. `withSpeech` keeps Speech out of the eager vendor chunk in Flint's Vite 8 build. If you customize the chunk groups, keep the `speech-engine` group ahead of `vendor`.

Mark each writable plain text or textarea field explicitly. Opt in separately for a single-record form action.

```go
description := fields.Textarea("description", "Description",
    fields.Editable(), fields.TextTool("dictation"),
)
actionDescription := fields.ForAction(description, fields.TextTool("dictation"))
```

## Recording and privacy

Open **Dictate** to load the engine and check the cached model marker. **Install** downloads and verifies the model. **Start recording** verifies the cached files before requesting the microphone. Silence and pause hints keep recording active. If streaming fails during capture, **Stop** retries transcription once on the device using the complete recording.

**Stop** releases the microphone and produces an editable preview. **Insert** confirms the text at the field's saved selection. Use **Cancel** or Escape inside the tool to discard the preview. Editing the original field revokes the active insertion. Submit or save the form normally.

TinyASR runs locally. The adapter keeps the preview in memory and never submits audio or partial transcripts. Confirmed text follows the normal form workflow, including validation and dependent field requests. The optional `loadDriver: () => Promise<SpeechDriver>` replaces TinyASR explicitly. Only supply trusted local drivers and import them lazily. There is no automatic cloud fallback.

Use HTTPS or localhost with Cache Storage, Web Crypto, WebAssembly, Worker, DecompressionStream, AudioWorklet, MediaRecorder and microphone permission. Offline recognition requires the application, engine code, worker, worklet and model to be available on the device. When Web Locks are available, the adapter coordinates model installs and microphone capture across tabs using the configured `cachePrefix` and falls back to in-tab locking otherwise. The adapter does not cache the entire panel.

## Package checks

`npm test` compiles the package and runs controller tests. `npm run check` also installs a fresh tarball into a temporary project with published SDKs and builds React and Vue with the extension both enabled and disabled. It verifies the slot owner and static dependencies of the entry point. The browser scenarios in Flint exercise actual field slots with the matching SDK builds.
