import assert from 'node:assert/strict'
import test from 'node:test'

import { secretCopy, secretState } from '../src/shared/oneTimeSecret.ts'

test('copy feedback belongs only to the current reveal, including late success or failure', async t => {
  let state = secretState('once')
  const copy = secretCopy(() => state, change => { state = { ...state, ...change } })
  const previous = Object.getOwnPropertyDescriptor(navigator, 'clipboard')
  const writeText = t.mock.fn(async (_value: string) => {})
  Object.defineProperty(navigator, 'clipboard', { configurable: true, value: { writeText } })
  t.after(() => {
    if (previous) Object.defineProperty(navigator, 'clipboard', previous)
    else Reflect.deleteProperty(navigator, 'clipboard')
  })
  await copy()
  assert.deepEqual(writeText.mock.calls[0].arguments, ['once'])
  assert.equal(state.copyStatus, 'copied')
  writeText.mock.mockImplementationOnce(async () => { throw new Error('blocked') })
  await copy()
  assert.equal(state.copyStatus, 'fallback')
  assert.equal(state.token, 'once')
  for (const fail of [false, true]) {
    const pending = Promise.withResolvers<void>()
    writeText.mock.mockImplementationOnce(() => pending.promise)
    const result = copy()
    state = secretState()
    await copy()
    state = secretState('another')
    if (fail) pending.reject(new Error('blocked'))
    else pending.resolve()
    await result
    assert.deepEqual(state, { token: 'another', copyStatus: 'idle' })
  }
  assert.equal(writeText.mock.callCount(), 4)
})
