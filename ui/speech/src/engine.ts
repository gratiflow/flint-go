import type { SpeechDriver, SpeechOptions } from '@gratiflow/speech'

export interface DictationOptions extends SpeechOptions {
  /** Exact driver language codes allowed for this application. Defaults to all model languages. */
  languages?: readonly string[]
  /** Only load trusted on-device drivers. Defaults to TinyASR. */
  loadDriver?: () => Promise<SpeechDriver>
}

export async function loadEngine({ baseURL, cachePrefix, loadDriver }: DictationOptions) {
  const [{ createSpeech }, capture, driver] = await Promise.all([
    import('@gratiflow/speech'),
    import('@gratiflow/speech/capture'),
    loadDriver ? loadDriver() : import('@gratiflow/speech/tinyasr').then(module => module.tinyASR),
  ])
  const speech = createSpeech(driver, { baseURL, cachePrefix })
  const canRecord = !!globalThis.navigator?.mediaDevices?.getUserMedia &&
    typeof MediaRecorder !== 'undefined' && (!driver.streaming ||
      (typeof AudioContext !== 'undefined' && typeof AudioWorkletNode !== 'undefined'))

  return { speech, canRecord, startCapture: capture.startCapture }
}
