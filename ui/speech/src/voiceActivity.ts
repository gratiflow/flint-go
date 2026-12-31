import type { Message } from './messages.js'

// A UI hint, not a speech detector. Never filter frames or finalize text on silence.
export function rms(frame: Float32Array): number {
  let sum = 0
  for (const sample of frame) sum += sample * sample
  return frame.length ? Math.sqrt(sum / frame.length) : 0
}

export const audible = 0.01

export function voiceActivity(): (level: number, durationMs: number) => Message {
  let quietMs = 0
  let heard = false
  return (level: number, durationMs: number): Message => {
    if (level >= audible) {
      heard = true
      quietMs = 0
    } else {
      quietMs += durationMs
    }
    if (!heard) return quietMs >= 3000 ? 'quiet' : 'speak'
    return quietMs >= 1500 ? 'pause' : 'recording'
  }
}
