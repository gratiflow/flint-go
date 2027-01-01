import assert from 'node:assert/strict'
import test from 'node:test'

import { PanelFetchError } from '../src/shared/panelFetch.ts'
import { classifyRequestOutcome, type RequestOutcomeKind } from '../src/shared/requestOutcome.ts'
import { classifyWriteReply, type ClassifiedWriteOutcome } from '../src/shared/writeState.ts'

const mismatch = { 'X-CSRF-Error': 'token-mismatch' }
const changed = { 'X-Flint-CSRF-Recovery': 'session-changed' }
const replies: [number, RequestOutcomeKind, ClassifiedWriteOutcome['kind'], HeadersInit?][] = [
  [200, 'ok', 'ok'],
  [204, 'ok', 'ok'],
  [422, 'validation', 'validation'],
  [409, 'conflict', 'conflict'],
  [401, 'session_changed', 'denied'],
  [419, 'session_changed', 'denied'],
  [403, 'session_changed', 'denied', mismatch],
  [401, 'session_changed', 'denied', changed],
  [419, 'session_changed', 'denied', changed],
  [403, 'session_changed', 'denied', changed],
  [403, 'denied', 'denied'],
  [403, 'denied', 'denied', { 'X-CSRF-Error': 'other' }],
  [404, 'denied', 'denied'],
  [400, 'error', 'error'],
  [405, 'error', 'error'],
  [429, 'error', 'error'],
  [500, 'unknown', 'unknown'],
  [503, 'unknown', 'unknown'],
  [0, 'unknown', 'unknown'],
]

test('raw responses and status-only replies agree without consuming bodies or expanding legacy write kinds', () => {
  for (const [status, kind, legacy, fields] of replies) {
    const data = { requestId: 'original' }
    const headers = new Headers(fields)
    const response = status === 0 ? Response.error() : new Response(status === 204 ? null : 'body', { status, headers })
    const reply = { status, headers, data }
    const label = JSON.stringify([status, fields])
    for (const outcome of [classifyRequestOutcome({ response, data }), classifyRequestOutcome(reply)]) {
      assert.equal(outcome.kind, kind, label)
      assert.equal(outcome.status, status, label)
      assert.equal(outcome.data, data, label)
    }
    assert.equal(response.bodyUsed, false)
    const write = classifyWriteReply(reply)
    assert.equal(write.kind, legacy, label)
    assert.equal(write.status, status, label)
    assert.equal(write.data, data, label)
  }
  assert.equal(classifyWriteReply().kind, 'unknown')
})

test('a local refusal carries its exact cause, code, message and dispatch guarantee', () => {
  const error = new PanelFetchError('route_not_enabled', 'Route not enabled for panelFetch')
  const outcome = classifyRequestOutcome({ error })
  assert.equal(outcome.kind, 'local_refusal')
  assert.equal(outcome.status, 0)
  assert.equal(outcome.dispatched, false)
  assert.equal(outcome.code, 'route_not_enabled')
  assert.equal(outcome.message, error.message)
  assert.equal(outcome.error, error)
})

test('cancellation wins over a late response or a transport error', () => {
  const signal = AbortSignal.abort()
  for (const input of [{ signal, status: 200 }, { signal, error: new TypeError('offline') },
    { error: new DOMException('left page', 'AbortError') }]) {
    assert.deepEqual(classifyRequestOutcome(input), { kind: 'aborted', status: 0, data: {} })
  }
})

test('network loss, unreadable success and opaque redirects never confirm a write', () => {
  const error = new TypeError('Failed to fetch')
  assert.equal(classifyRequestOutcome({ error }).kind, 'unknown')
  assert.equal(classifyRequestOutcome({ error, status: 200 }).kind, 'unknown')
  // A nonzero sentinel also exercises the redirect check independently of status 0.
  for (const status of [0, 200]) {
    const result = classifyRequestOutcome({ response: { type: 'opaqueredirect', status, headers: new Headers() } })
    assert.equal(result.kind, 'unknown')
    assert.equal(result.status, status)
  }
})
