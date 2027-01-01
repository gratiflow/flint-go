import assert from 'node:assert/strict'
import test, { type TestContext } from 'node:test'

import {
  createBoundCommandEditor, createCommandEditorState, type CommandApplyRequest, type CommandAttemptRef,
  type CommandEditorOptions, type CommandLookupRequest,
} from '../src/shared/commandEditor.ts'
import { PanelFetchError } from '../src/shared/panelFetch.ts'

const preview = async () => ({ status: 200, data: { version: 'opaque:1', summary: 'Update 2 entries' } })
const applied = { status: 200, data: { applied: true } }

test('a command requires a current preview, ignores duplicate submits and freezes the approved input', async () => {
  const delayed = Promise.withResolvers<void>()
  const requests: CommandApplyRequest[] = []
  const input = { tags: ['A'] }
  const editor = createCommandEditorState(input, {
    preview,
    apply: async request => {
      requests.push(request)
      await delayed.promise
      return applied
    },
  })
  await editor.confirm()
  await editor.preview()
  assert.equal(editor.getState().confirmation?.summary, 'Update 2 entries')
  assert.equal(editor.getState().canPreview, false)
  assert.equal(editor.getState().locked, false)
  editor.setValue('tags', ['B'])
  await editor.confirm()
  assert.equal(requests.length, 0)
  await editor.preview()
  const saving = editor.confirm()
  await editor.confirm()
  editor.setValue('tags', ['C'])
  assert.equal(editor.getState().busy, true)
  assert.equal(editor.getState().locked, true)
  assert.equal(editor.getState().canPreview, false)
  assert.equal(editor.getState().canRetry, false)
  assert.equal(requests.length, 1)
  assert.deepEqual(requests[0].values.tags, ['B'])
  assert.ok(Object.isFrozen(requests[0].values.tags))
  assert.equal(requests[0].version, 'opaque:1')
  assert.ok(requests[0].requestId)
  delayed.resolve()
  await saving
  assert.equal(editor.getState().dirty, false)
  assert.equal(editor.getState().applied, true)
  assert.equal(editor.getState().locked, false)
  await editor.confirm()
  assert.equal(requests.length, 1)
})

test('editing cancels a stale preview even if the transport ignores abort', async () => {
  const delayed = Promise.withResolvers<void>()
  let signal: AbortSignal | undefined
  const editor = createCommandEditorState({ count: 1 }, {
    preview: async request => {
      signal = request.signal
      await delayed.promise
      return preview()
    },
    apply: async () => assert.fail(),
  })
  const running = editor.preview()
  editor.setValue('count', 2)
  assert.equal(signal?.aborted, true)
  delayed.resolve()
  await running
  assert.equal(editor.getState().confirmation, undefined)
  assert.equal(editor.getState().busy, false)
})

test('validation, access denial and conflict require another preview', async () => {
  for (const status of [422, 403, 409]) {
    let calls = 0
    const editor = createCommandEditorState({ count: 1 }, {
      preview,
      apply: async () => {
        calls++
        return { status, data: { message: 'rejected', errors: { count: 'invalid' } } }
      },
    })
    editor.setValue('count', 3)
    await editor.preview()
    await editor.confirm()
    await editor.confirm()
    assert.equal(calls, 1)
    const state = editor.getState()
    assert.equal(state.values.count, 3)
    assert.equal(state.confirmation, undefined)
    assert.equal(state.canRetry, false)
    if (status === 422) assert.equal(state.errors.count, 'invalid')
    if (status === 403) assert.equal(state.denied, 403)
    if (status === 409) assert.equal(state.phase, 'conflict')
  }
})

test('failed and malformed previews are safe to repeat without an apply or an edit', async () => {
  const failures: CommandEditorOptions['preview'][] = [
    async () => { throw new Error('offline') },
    async () => ({ status: 503 }),
    async () => ({ status: 200, data: { summary: 'missing token' } }),
  ]
  for (const failure of failures) {
    let calls = 0
    const editor = createCommandEditorState({}, {
      idempotent: true,
      preview: async request => ++calls === 1 ? failure(request) : preview(),
      apply: async () => assert.fail(),
    })
    await editor.preview()
    const state = editor.getState()
    assert.equal(state.phase, 'error')
    assert.match(state.message, /preview/)
    assert.equal(state.confirmation, undefined)
    assert.equal(state.canRetry, false)
    assert.equal(state.canPreview, true)
    assert.equal(state.locked, false)
    await editor.confirm()
    await editor.preview()
    assert.equal(editor.getState().confirmation?.version, 'opaque:1')
  }
})

test('a conflict without a message requires a fresh preview and explicit approval', async () => {
  let writes = 0
  const editor = createCommandEditorState({}, {
    preview,
    apply: async () => ++writes === 1 ? { status: 409 } : applied,
  })
  await editor.preview()
  await editor.confirm()
  assert.equal(editor.getState().phase, 'conflict')
  assert.match(editor.getState().message, /Preview/)
  assert.equal(editor.getState().canPreview, true)
  assert.equal(editor.getState().canRetry, false)
  await editor.confirm()
  await editor.preview()
  assert.equal(writes, 1)
  await editor.confirm()
  assert.equal(editor.getState().applied, true)
})

test('unknown writes lock input, only explicit idempotent retries reuse the exact body', async () => {
  const failures: CommandEditorOptions['apply'][] = [
    async () => { throw new Error('lost response') },
    async () => ({ status: 503 }),
    async () => ({ status: 200, data: {} }),
  ]
  for (const failure of failures) {
    for (const idempotent of [false, true]) {
      const bodies: unknown[] = []
      const editor = createCommandEditorState({ count: 1 }, {
        idempotent, preview,
        apply: async request => {
          const { signal, ...body } = request
          assert.equal(signal.aborted, false)
          bodies.push(body)
          return bodies.length === 1 ? failure(request) : applied
        },
      })
      await editor.preview()
      await editor.confirm()
      assert.equal(editor.getState().phase, 'unknown')
      assert.equal(editor.getState().canPreview, false)
      assert.equal(editor.getState().locked, true)
      assert.equal(editor.getState().canRetry, idempotent)
      editor.setValue('count', 2)
      editor.reset()
      await editor.preview()
      await editor.confirm()
      assert.equal(editor.getState().values.count, 1)
      assert.equal(bodies.length, 1)
      await Promise.all([editor.retry(), editor.retry()])
      assert.equal(bodies.length, idempotent ? 2 : 1)
      if (idempotent) assert.deepEqual(bodies[0], bodies[1])
      assert.equal(editor.getState().applied, idempotent)
    }
  }
})

test('a refused first confirmation unlocks the draft for a new preview and apply', async () => {
  const error = new PanelFetchError('invalid_target', 'Invalid command target')
  const requests: CommandApplyRequest[] = []
  const editor = createCommandEditorState({ count: 1 }, {
    idempotent: true, preview,
    apply: async request => {
      requests.push(request)
      if (requests.length === 1) throw error
      return applied
    },
  })
  await editor.preview()
  await editor.confirm()
  const state = editor.getState()
  assert.equal(state.phase, 'error')
  assert.equal(state.message, error.message)
  assert.equal(state.locked, false)
  assert.equal(state.canPreview, true)
  assert.equal(state.canRetry, false)
  await editor.retry()
  editor.setValue('count', 2)
  await editor.preview()
  await editor.confirm()
  assert.deepEqual(requests.map(request => request.values.count), [1, 2])
  assert.notEqual(requests[0].requestId, requests[1].requestId)
  assert.equal(editor.getState().applied, true)
})

for (const failure of ['500', 'network']) {
  test(`a refused retry after ${failure} keeps the approved body and request ID until confirmed`, async () => {
    const bodies: Omit<CommandApplyRequest, 'signal'>[] = []
    const editor = createCommandEditorState({ count: 1 }, {
      idempotent: true, preview,
      apply: async ({ signal, ...body }) => {
        bodies.push(structuredClone(body))
        if (bodies.length === 1) {
          if (failure === 'network') throw new TypeError('Failed to fetch')
          return { status: 500 }
        }
        if (bodies.length === 2) throw new PanelFetchError('invalid_policy', 'Invalid panel fetch policy')
        return applied
      },
    })
    await editor.preview()
    await editor.confirm()
    assert.equal(editor.getState().phase, 'unknown')
    assert.ok(bodies[0].requestId)
    assert.deepEqual(bodies[0], { values: { count: 1 }, version: 'opaque:1', requestId: bodies[0].requestId })
    const retry = editor.retry()
    assert.equal(editor.getState().busy, true)
    assert.equal(editor.getState().locked, true)
    assert.equal(editor.getState().canRetry, false)
    await retry
    assert.deepEqual(bodies, [bodies[0], bodies[0]])
    assert.equal(editor.getState().phase, 'unknown')
    assert.equal(editor.getState().locked, true)
    assert.equal(editor.getState().canPreview, false)
    assert.equal(editor.getState().canRetry, true)
    editor.setValue('count', 2)
    editor.reset()
    assert.equal(editor.getState().values.count, 1)
    await editor.retry()
    assert.deepEqual(bodies, [bodies[0], bodies[0], bodies[0]])
    assert.equal(editor.getState().applied, true)
    assert.equal(editor.getState().locked, false)
    assert.equal(editor.getState().canRetry, false)
  })
}

test('a rejected retry cannot erase an unresolved command or change its key', async () => {
  for (const status of [429, 403, 409, 422]) {
    const ids: string[] = []
    const editor = createCommandEditorState({ count: 1 }, {
      idempotent: true, preview,
      apply: async ({ requestId }) => {
        ids.push(requestId)
        if (ids.length === 1) return { status: 503 }
        if (ids.length === 2) return { status }
        return applied
      },
    })
    await editor.preview()
    await editor.confirm()
    await editor.retry()
    assert.equal(editor.getState().phase, 'unknown')
    assert.equal(editor.getState().canRetry, true)
    editor.setValue('count', 2)
    await editor.preview()
    await editor.confirm()
    assert.equal(editor.getState().values.count, 1)
    await editor.retry()
    assert.equal(editor.getState().applied, true)
    assert.deepEqual(ids, [ids[0], ids[0], ids[0]])
  }
})

const committed = { status: 200, data: { status: 'committed' as const } }
const removal = {
  target: 'external:remove',
  preview,
  apply: async () => ({ status: 503 }),
  lookup: async () => committed,
}
const removalKey = 'flint:command-attempt:%2Fadmin%2F::external%3Aremove'
const reference = { target: removal.target, requestId: '0123456789abcdef'.repeat(2), version: 'opaque:1' }

function memoryStorage() {
  const items = new Map<string, string>()
  return {
    items,
    getItem: (key: string) => items.get(key) ?? null,
    setItem: (key: string, value: string) => { items.set(key, value) },
    removeItem: (key: string) => { items.delete(key) },
  }
}

function browserTab(t: TestContext) {
  const sessionStorage = memoryStorage()
  const meta = new Map([['flint-base-path', '/admin']])
  const document = {
    querySelector(selector: string) {
      const name = /^meta\[name="(.+)"\]$/.exec(selector)?.[1]
      return name && meta.has(name) ? { content: meta.get(name) } : null
    },
  }
  const historyAccess = t.mock.fn()
  const window = {
    location: { href: 'https://example.test/admin' },
    sessionStorage,
    get history() { historyAccess(); return {} },
    set history(value) { historyAccess(value) },
  }
  for (const [key, value] of Object.entries({ window, document })) {
    const previous = Object.getOwnPropertyDescriptor(globalThis, key)
    Object.defineProperty(globalThis, key, { configurable: true, value })
    t.after(() => {
      if (previous) Object.defineProperty(globalThis, key, previous)
      else Reflect.deleteProperty(globalThis, key)
    })
  }
  t.after(() => assert.equal(historyAccess.mock.callCount(), 0))
  return { meta, sessionStorage }
}

type Editor = ReturnType<typeof createCommandEditorState>

async function submit(editor: Editor) {
  await editor.preview()
  await editor.confirm()
}

function assertLocked(editor: Editor, attempt: CommandAttemptRef, canRetry = false) {
  assert.partialDeepStrictEqual(editor.getState(), {
    locked: true, phase: 'unknown', applied: false, canPreview: false, canRetry, canLookup: true, attempt,
  })
}

test('an invitation stores only its reference before dispatch and survives unmount for lookup on reload', async t => {
  const { meta, sessionStorage } = browserTab(t)
  meta.set('flint-session-binding', 'current')
  sessionStorage.setItem('flint:history-session:/admin/', 'current')
  const key = 'flint:command-attempt:%2Fadmin%2F::invitation'
  const delayed = Promise.withResolvers<void>()
  const values = {
    payload: 'private-input', password: 'private-password', proof: 'private-proof',
    secret: 'private-secret', token: 'private-token',
  }
  let atDispatch: string | null = null
  const apply = t.mock.fn(async (_request: CommandApplyRequest) => {
    atDispatch = sessionStorage.getItem(key)
    await delayed.promise
    return applied
  })
  const lookup = t.mock.fn(async (_request: CommandLookupRequest) => committed)
  const options = { target: 'invitation', idempotent: true, preview, apply, lookup }
  const editor = createCommandEditorState(values, options)
  const unmount = editor.subscribe(() => {})
  await editor.preview()
  const saving = editor.confirm()
  assert.equal(apply.mock.callCount(), 1)
  const { requestId, signal } = apply.mock.calls[0].arguments[0]
  assert.match(requestId, /^[0-9a-f]{32}$/)
  const attempt = { requestId, target: 'invitation', version: 'opaque:1' }
  assert.ok(atDispatch)
  const stored = JSON.parse(atDispatch)
  assert.deepEqual(Object.keys(stored).sort(), ['requestId', 'target', 'version'])
  assert.deepEqual(stored, attempt)
  assert.doesNotMatch(atDispatch, /values|payload|password|proof|secret|token|summary|private-|Update 2 entries/)
  assert.equal(sessionStorage.items.size, 2)
  unmount()
  assert.equal(signal.aborted, true)
  delayed.resolve()
  await saving
  assert.equal(sessionStorage.getItem(key), atDispatch)

  const reloaded = createCommandEditorState({}, options)
  assertLocked(reloaded, attempt)
  assert.deepEqual(reloaded.getState().values, {})
  await reloaded.retry()
  await reloaded.confirm()
  await reloaded.lookup()
  assert.equal(lookup.mock.callCount(), 1)
  const { signal: lookupSignal, ...checked } = lookup.mock.calls[0].arguments[0]
  assert.equal(lookupSignal.aborted, false)
  assert.deepEqual(checked, attempt)
  assert.equal(apply.mock.callCount(), 1)
  assert.partialDeepStrictEqual(reloaded.getState(), {
    applied: true, reconciliation: 'committed', locked: false, canRetry: false, canLookup: false, attempt: undefined,
  })
  assert.equal(sessionStorage.getItem(key), null)
})

test('corrupt, unbound or expanded references are purged instead of restoring a command', t => {
  const { meta, sessionStorage } = browserTab(t)
  meta.set('flint-session-binding', 'bound')
  sessionStorage.setItem('flint:history-session:/admin/', 'bound')
  const variants = (field: string, values: unknown[]) =>
    values.map(value => JSON.stringify({ ...reference, [field]: value }))
  const bad = [
    '', '{', 'null', '5', '"string"', '[]', '{}', JSON.stringify({ ...reference, version: undefined }),
    ...['values', 'secret', 'token', 'proof', 'password', 'summary'].map(key =>
      JSON.stringify({ ...reference, [key]: 'bad' })),
    ...variants('requestId', [null, 1, 'f'.repeat(31), 'f'.repeat(33), 'G'.repeat(32), 'F'.repeat(32)]),
    ...variants('version', ['', ' leading', 'trailing ', 'v\n1', 'v\u00001', 'v\u007f1', 'x'.repeat(513), 1]),
    ...variants('target', ['another', null]),
  ]
  for (const entry of bad) {
    sessionStorage.setItem(removalKey, entry)
    const editor = createCommandEditorState({}, removal)
    assert.equal(editor.getState().attempt, undefined, entry)
    assert.equal(editor.getState().canPreview, true, entry)
    assert.equal(sessionStorage.getItem(removalKey), null, entry)
  }
  const longest = { ...reference, version: 'x'.repeat(512) }
  sessionStorage.setItem(removalKey, JSON.stringify(longest))
  assertLocked(createCommandEditorState({}, removal), longest)
})

test('browser storage requires a matching session binding or an explicit host scope, and always a lookup', async t => {
  const { meta, sessionStorage } = browserTab(t)
  const scoped = { ...removal, attemptScope: 'owner:one' }
  const key = 'flint:command-attempt:%2Fadmin%2F:owner%3Aone:external%3Aremove'
  for (const attemptScope of [undefined, '', 'bad\nscope', 'x'.repeat(257)]) {
    const editor = createCommandEditorState({}, { ...removal, attemptScope })
    await submit(editor)
    assert.equal(editor.getState().locked, true)
    assert.equal(sessionStorage.items.size, 0)
  }
  const editor = createCommandEditorState({}, scoped)
  await submit(editor)
  const attempt = editor.getState().attempt!
  assert.deepEqual(JSON.parse(sessionStorage.getItem(key)!), attempt)
  assertLocked(createCommandEditorState({}, scoped), attempt)
  assert.equal(createCommandEditorState({}, { ...scoped, attemptScope: 'owner:two' }).getState().locked, false)

  meta.set('flint-session-binding', 'current')
  sessionStorage.setItem('flint:history-session:/', 'current')
  for (const binding of [null, 'previous']) {
    if (binding) sessionStorage.setItem('flint:history-session:/admin/', binding)
    const isolated = createCommandEditorState({}, scoped)
    assert.equal(isolated.getState().locked, false)
    await submit(isolated)
    assert.equal(isolated.getState().locked, true)
    assert.deepEqual(JSON.parse(sessionStorage.getItem(key)!), attempt)
  }
  sessionStorage.setItem('flint:history-session:/admin/', 'current')
  assertLocked(createCommandEditorState({}, scoped), attempt)
  const read = t.mock.method(sessionStorage, 'getItem')
  const write = t.mock.method(sessionStorage, 'setItem')
  const remove = t.mock.method(sessionStorage, 'removeItem')
  const noLookup = createCommandEditorState({}, { ...scoped, lookup: undefined })
  await submit(noLookup)
  assert.equal(noLookup.getState().attempt, undefined)
  assert.equal(noLookup.getState().canLookup, false)
  for (const method of [read, write, remove]) assert.equal(method.mock.callCount(), 0)
})

test('root and nested panels persist and reconcile independent attempts for the same owner and target', async t => {
  const { meta, sessionStorage } = browserTab(t)
  const options = { ...removal, attemptScope: 'owner' }
  const admin = createCommandEditorState({}, options)
  await submit(admin)
  meta.set('flint-base-path', '/')
  const root = createCommandEditorState({}, options)
  assert.equal(root.getState().locked, false)
  await submit(root)
  assert.deepEqual([...sessionStorage.items.keys()], [
    'flint:command-attempt:%2Fadmin%2F:owner:external%3Aremove',
    'flint:command-attempt:%2F:owner:external%3Aremove',
  ])
  await createCommandEditorState({}, options).lookup()
  assert.equal(sessionStorage.items.size, 1)
  meta.set('flint-base-path', '/admin')
  assertLocked(createCommandEditorState({}, options), admin.getState().attempt!)
})

for (const method of ['getItem', 'setItem', 'removeItem'] as const) {
  test('a throwing storage.' + method + ' does not prevent in-memory reconciliation', async t => {
    const storage = memoryStorage()
    const blocked = t.mock.method(storage, method, () => { throw new Error('Storage disabled') })
    const apply = t.mock.fn(removal.apply)
    const lookup = t.mock.fn(removal.lookup)
    const editor = createCommandEditorState({}, { ...removal, storage, apply, lookup })
    await submit(editor)
    assert.equal(apply.mock.callCount(), 1)
    assert.equal(editor.getState().canLookup, true)
    await editor.lookup()
    assert.ok(blocked.mock.callCount() > 0)
    assert.equal(lookup.mock.callCount(), 1)
    assert.equal(editor.getState().applied, true)
    assert.equal(editor.getState().locked, false)
  })
}

async function lostRemoval({
  idempotent = false, lookup = removal.lookup, retry = async () => applied,
}: Pick<CommandEditorOptions, 'idempotent' | 'lookup'> & { retry?: CommandEditorOptions['apply'] } = {}) {
  const storage = memoryStorage()
  const writes: Omit<CommandApplyRequest, 'signal'>[] = []
  const checks: CommandLookupRequest[] = []
  const options: CommandEditorOptions = {
    ...removal, idempotent, storage,
    async apply(request) {
      const { signal, ...body } = request
      writes.push(structuredClone(body))
      return writes.length === 1 ? removal.apply() : retry(request)
    },
    lookup(request) {
      checks.push(request)
      return lookup(request)
    },
  }
  const editor = createCommandEditorState({ members: ['member-1'] }, options)
  await submit(editor)
  assert.equal(writes.length, 1)
  const attempt = { requestId: writes[0].requestId, target: removal.target, version: 'opaque:1' }
  assertLocked(editor, attempt, idempotent)
  assert.deepEqual(JSON.parse(storage.getItem(removalKey)!), attempt)
  return { editor, options, storage, writes, checks, attempt }
}

const notExecuted = async () => ({ status: 200, data: { status: 'not_executed' as const } })

test('StrictMode resubscription checks a lost external removal once, without reapplying on reload', async t => {
  const { sessionStorage } = browserTab(t)
  const apply = t.mock.fn(removal.apply)
  const lookup = t.mock.fn(async (_request: CommandLookupRequest) => committed)
  const options = { ...removal, idempotent: true, attemptScope: 'owner', apply, lookup }
  const first = createCommandEditorState({ members: ['member-1'] }, options)
  await submit(first)
  const attempt = first.getState().attempt!
  const restored = createCommandEditorState({}, options)
  assertLocked(restored, attempt)
  const unsubscribe = restored.subscribe(() => {})
  unsubscribe()
  const stop = restored.subscribe(() => {})
  assert.equal(lookup.mock.callCount(), 0)
  await new Promise(resolve => setImmediate(resolve))
  assert.equal(lookup.mock.callCount(), 1)
  const { signal, ...checked } = lookup.mock.calls[0].arguments[0]
  assert.equal(signal.aborted, false)
  assert.deepEqual(checked, attempt)
  assert.equal(apply.mock.callCount(), 1)
  assert.equal(sessionStorage.items.size, 0)
  assert.equal(restored.getState().applied, true)
  assert.equal(restored.getState().reconciliation, 'committed')
  stop()
})

test('auto lookup is cancellable before dispatch and does not poll after an unresolved result', async () => {
  const { options, checks, writes, attempt } = await lostRemoval({ lookup: async () => ({ status: 200 }) })
  for (const autoLookup of [false, true]) {
    const restored = createCommandEditorState({}, { ...options, autoLookup })
    const stop = restored.subscribe(() => {})
    if (autoLookup) stop()
    await Promise.resolve()
    assert.equal(checks.length, 0)
    if (!autoLookup) stop()
  }
  const restored = createCommandEditorState({}, options)
  const stop = restored.subscribe(() => {})
  await new Promise(resolve => setImmediate(resolve))
  assertLocked(restored, attempt)
  assert.equal(restored.getState().reconciliation, 'unknown')
  stop()
  const again = restored.subscribe(() => {})
  await Promise.resolve()
  assert.equal(checks.length, 1)
  assert.equal(writes.length, 1)
  again()
})

test('a conclusive lookup clears denial and validation left by a rejected idempotent replay', async () => {
  for (const status of [403, 422]) {
    const { editor, storage, writes } = await lostRemoval({
      idempotent: true, retry: async () => ({ status, data: { errors: { members: 'invalid' } } }),
    })
    await editor.retry()
    if (status === 403) assert.equal(editor.getState().denied, 403)
    else assert.equal(editor.getState().errors.members, 'invalid')
    await editor.lookup()
    const state = editor.getState()
    assert.partialDeepStrictEqual(state, {
      reconciliation: 'committed', phase: 'idle', locked: false, applied: true,
      denied: undefined, attempt: undefined, canRetry: false, dirty: false,
    })
    assert.deepEqual(state.errors, {})
    assert.equal(storage.items.size, 0)
    editor.setValue('members', ['member-2'])
    assert.equal(editor.getState().denied, undefined)
    assert.deepEqual(editor.getState().errors, {})
    assert.equal(writes.length, 2)
  }
})

test('proof of non-execution after reload requires new consent and a new request ID', async () => {
  const { options, storage, writes, checks, attempt } = await lostRemoval({ idempotent: true, lookup: notExecuted })
  const restored = createCommandEditorState({ members: ['member-2'] }, options)
  assertLocked(restored, attempt)
  await restored.lookup()
  assert.equal(checks.length, 1)
  assert.equal(storage.items.size, 0)
  assert.partialDeepStrictEqual(restored.getState(), {
    locked: false, applied: false, reconciliation: 'not_executed', canPreview: true, canRetry: false, attempt: undefined,
  })
  await restored.retry()
  await restored.confirm()
  await restored.preview()
  assert.equal(writes.length, 1)
  await restored.confirm()
  assert.equal(writes.length, 2)
  assert.notEqual(writes[1].requestId, attempt.requestId)
  assert.deepEqual(writes[1].values, { members: ['member-2'] })
  assert.equal(restored.getState().applied, true)
  assert.equal(storage.items.size, 0)
})

for (const result of [200, 409, 422, 403, 'local refusal', 503, 'network', 'malformed success']) {
  test('proof of non-execution allows a single fresh dispatch when the retry returns ' + result, async () => {
    let dispatches = 0
    const { editor, storage, writes, attempt } = await lostRemoval({
      lookup: notExecuted,
      retry: async () => {
        if (++dispatches > 1 || result === 200) return applied
        if (result === 'network') throw new TypeError('offline')
        if (result === 'local refusal') throw new PanelFetchError('invalid_target', 'Invalid target')
        if (result === 'malformed success') return { status: 200, data: {} }
        return { status: Number(result) }
      },
    })
    await editor.lookup()
    assert.partialDeepStrictEqual(editor.getState(), {
      reconciliation: 'not_executed', locked: false, applied: false,
      canPreview: true, canRetry: true, canLookup: false,
    })
    assert.equal(storage.items.size, 0)
    const retry = editor.retry()
    assert.deepEqual(JSON.parse(storage.getItem(removalKey)!), attempt)
    assert.equal(editor.getState().canRetry, false)
    await Promise.all([retry, editor.retry(), editor.confirm()])
    const original = { values: { members: ['member-1'] }, requestId: attempt.requestId, version: 'opaque:1' }
    assert.deepEqual(writes, [original, original])
    assert.equal(editor.getState().reconciliation, undefined)
    await editor.retry()
    await editor.confirm()
    assert.equal(writes.length, 2)
    if (result === 200) {
      assert.equal(storage.items.size, 0)
      assert.partialDeepStrictEqual(editor.getState(), {
        applied: true, locked: false, canRetry: false, attempt: undefined, dirty: false,
      })
    } else if (result === 503 || result === 'network' || result === 'malformed success') {
      assertLocked(editor, attempt)
      assert.deepEqual(JSON.parse(storage.getItem(removalKey)!), attempt)
    } else {
      assert.equal(storage.items.size, 0)
      assert.partialDeepStrictEqual(editor.getState(), {
        applied: false, attempt: undefined, locked: false, canPreview: true, canRetry: false, confirmation: undefined,
      })
      if (result === 409) assert.equal(editor.getState().phase, 'conflict')
      if (result === 422) assert.equal(editor.getState().outcome, 'validation')
      if (result === 403) assert.equal(editor.getState().denied, 403)
      if (result === 'local refusal') assert.equal(editor.getState().outcome, 'local_refusal')
      await editor.preview()
      assert.equal(writes.length, 2)
      await editor.confirm()
      assert.equal(writes.length, 3)
      assert.notEqual(writes[2].requestId, attempt.requestId)
      assert.equal(editor.getState().applied, true)
    }
  })
}

test('editing, previewing or resetting revokes permission to retry a proven unexecuted removal', async () => {
  for (const action of ['setValue', 'preview', 'reset']) {
    const { editor, writes, storage } = await lostRemoval({ lookup: notExecuted })
    await editor.lookup()
    assert.equal(editor.getState().canRetry, true)
    if (action === 'setValue') editor.setValue('members', ['member-2'])
    if (action === 'preview') await editor.preview()
    if (action === 'reset') editor.reset()
    assert.equal(editor.getState().attempt, undefined, action)
    assert.equal(editor.getState().reconciliation, undefined, action)
    assert.equal(editor.getState().canRetry, false, action)
    await editor.retry()
    assert.equal(writes.length, 1, action)
    assert.equal(storage.items.size, 0, action)
  }
})

test('pending takes precedence over idempotency until another check confirms the removal', async () => {
  let pending = true
  const { editor, writes, checks, attempt, storage } = await lostRemoval({
    idempotent: true,
    lookup: async () => pending ? { status: 200, data: { status: 'pending' } } : removal.lookup(),
  })
  await editor.lookup()
  assertLocked(editor, attempt)
  assert.equal(editor.getState().reconciliation, 'pending')
  assert.deepEqual(JSON.parse(storage.getItem(removalKey)!), attempt)
  await editor.retry()
  pending = false
  await editor.lookup()
  assert.equal(checks.length, 2)
  assert.equal(writes.length, 1)
  assert.equal(editor.getState().applied, true)
  assert.equal(storage.items.size, 0)
})

test('unknown and malformed 200 replies allow only an explicit idempotent retry with the original input', async () => {
  for (const body of ['{"status":"unknown"}', '{}', '{"status":"done"}', '{"status":1}']) {
    for (const idempotent of [true, false]) {
      const { editor, options, writes, checks, attempt, storage } = await lostRemoval({
        idempotent, lookup: async () => ({ status: 200, data: JSON.parse(body) }),
      })
      const restored = createCommandEditorState({}, options)
      for (const current of [restored, editor]) {
        await current.lookup()
        assertLocked(current, attempt, idempotent && current === editor)
        assert.equal(current.getState().reconciliation, 'unknown')
        assert.deepEqual(JSON.parse(storage.getItem(removalKey)!), attempt)
        assert.equal(writes.length, 1)
        await current.retry()
      }
      assert.equal(checks.length, 2)
      assert.equal(writes.length, idempotent ? 2 : 1)
      if (idempotent) {
        assert.deepEqual(writes[1], writes[0])
        assert.equal(storage.items.size, 0)
      }
    }
  }
})

for (const status of [401, 403, 404, 419]) {
  test('lookup denial ' + status + ' never proves non-execution or permits even an idempotent retry', async () => {
    const { editor, writes, checks, attempt, storage } = await lostRemoval({
      idempotent: true, lookup: async () => ({ status, data: { status: 'not_executed' } }),
    })
    await editor.lookup()
    assertLocked(editor, attempt)
    assert.equal(editor.getState().denied, status)
    assert.equal(editor.getState().reconciliation, undefined)
    await editor.retry()
    await editor.confirm()
    assert.equal(checks.length, 1)
    assert.equal(writes.length, 1)
    assert.deepEqual(JSON.parse(storage.getItem(removalKey)!), attempt)
  })
}

async function checkFailedLookups(lock: 'pending' | number, refusals: PanelFetchError[]) {
  const expected = lock === 'pending'
    ? { reconciliation: 'pending', denied: undefined }
    : { reconciliation: undefined, denied: lock }
  const failures = [
    [503, 'unknown', 'Lookup unavailable'],
    [new TypeError('offline'), 'unknown', 'The result could not be confirmed. Check the record before retrying.'],
    [409, 'conflict', 'Stale version'],
    [422, 'validation', 'Invalid reference'],
    ...refusals.map(error => [error, 'local_refusal', error.message] as const),
  ] as const

  for (const result of ['unknown', 'committed'] as const) {
    let lookup: NonNullable<CommandEditorOptions['lookup']> = async () =>
      lock === 'pending' ? { status: 200, data: { status: 'pending' } } : { status: lock }
    const { editor, writes, attempt, storage } = await lostRemoval({
      idempotent: true, lookup: request => lookup(request),
    })
    await editor.lookup()
    assert.partialDeepStrictEqual(editor.getState(), expected)
    assertLocked(editor, attempt)
    assert.deepEqual(JSON.parse(storage.getItem(removalKey)!), attempt)
    for (const [failure, outcome, message] of failures) {
      lookup = async () => {
        if (failure instanceof Error) throw failure
        return { status: failure, data: { message } }
      }
      await editor.lookup()
      assert.partialDeepStrictEqual(editor.getState(), { ...expected, outcome, message })
      assertLocked(editor, attempt)
      await editor.retry()
      assert.equal(writes.length, 1)
      assert.deepEqual(JSON.parse(storage.getItem(removalKey)!), attempt)
    }

    lookup = async () => ({ status: 200, data: { status: result } })
    await editor.lookup()
    assert.partialDeepStrictEqual(editor.getState(), { reconciliation: result, denied: undefined })
    if (result === 'unknown') {
      assertLocked(editor, attempt, true)
      assert.deepEqual(JSON.parse(storage.getItem(removalKey)!), attempt)
    } else {
      assert.partialDeepStrictEqual(editor.getState(), {
        applied: true, locked: false, canRetry: false, attempt: undefined,
      })
      assert.equal(storage.items.size, 0)
    }
    assert.equal(writes.length, 1)
  }
}

test('failed lookups preserve the retry lock on a pending command until an authoritative reply', async () => {
  await checkFailedLookups('pending', [
    new PanelFetchError('route_not_enabled', 'Route not enabled for panelFetch'),
    // @ts-expect-error A runtime refusal with an unrecognized code must also preserve the lock.
    new PanelFetchError('route_not_allowed', 'Route not allowed'),
  ])
})

test('failed lookups preserve the retry lock on a denied command until an authoritative reply', async () => {
  for (const status of [401, 403, 404, 419]) {
    await checkFailedLookups(status, [new PanelFetchError('invalid_policy', 'Invalid panel fetch policy')])
  }
})

test('local refusals, conflicts, validation and transport failures leave the original attempt unresolved', async () => {
  const cases: [string, NonNullable<CommandEditorOptions['lookup']>][] = [
    ['local_refusal', async () => { throw new PanelFetchError('invalid_target', 'Invalid target') }],
    ['conflict', async () => ({ status: 409 })],
    ['validation', async () => ({ status: 422 })],
    ['unknown', async () => ({ status: 503 })],
    ['unknown', async () => { throw new TypeError('offline') }],
  ]
  for (const [outcome, lookup] of cases) {
    const { editor, writes, checks, attempt, storage } = await lostRemoval({ lookup })
    await editor.lookup()
    assertLocked(editor, attempt)
    assert.equal(editor.getState().outcome, outcome)
    assert.equal(editor.getState().reconciliation, 'unknown')
    await editor.retry()
    assert.equal(writes.length, 1)
    assert.equal(checks.length, 1)
    assert.deepEqual(JSON.parse(storage.getItem(removalKey)!), attempt)
  }
})

test('an in-flight lookup excludes a second check, replay, confirmation, preview, edits and reset', async () => {
  const delayed = Promise.withResolvers<void>()
  const { editor, writes, checks, attempt, storage } = await lostRemoval({
    idempotent: true, lookup: async () => {
      await delayed.promise
      return notExecuted()
    },
  })
  const checking = editor.lookup()
  const state = editor.getState()
  assert.partialDeepStrictEqual(state, {
    busy: true, checking: true, locked: true, canLookup: false, canRetry: false, canPreview: false,
  })
  const duplicate = editor.lookup()
  const replay = editor.retry()
  const confirm = editor.confirm()
  const preview = editor.preview()
  editor.setValue('members', ['another'])
  editor.reset({ members: [] })
  assert.equal(editor.getState(), state)
  assert.deepEqual(state.values, { members: ['member-1'] })
  assert.equal(checks.length, 1)
  assert.equal(writes.length, 1)
  assert.deepEqual(JSON.parse(storage.getItem(removalKey)!), attempt)
  delayed.resolve()
  await Promise.all([checking, duplicate, replay, confirm, preview])
  assert.equal(checks.length, 1)
  assert.equal(writes.length, 1)
  assert.equal(editor.getState().canRetry, true)
  assert.equal(editor.getState().checking, false)
})

test('last unsubscribe aborts lookup and a late commit cannot settle a newer check or clear its reference', async () => {
  const first = Promise.withResolvers<void>()
  const second = Promise.withResolvers<void>()
  let calls = 0
  const { options, writes, checks, attempt, storage } = await lostRemoval({
    lookup: async () => {
      if (++calls === 1) {
        await first.promise
        return removal.lookup()
      }
      await second.promise
      return { status: 200, data: { status: 'pending' } }
    },
  })
  const restored = createCommandEditorState({}, options)
  const stop = restored.subscribe(() => {})
  const alsoStop = restored.subscribe(() => {})
  const original = restored.lookup()
  stop()
  assert.equal(checks[0].signal.aborted, false)
  alsoStop()
  assert.equal(checks[0].signal.aborted, true)
  assertLocked(restored, attempt)
  const unsubscribe = restored.subscribe(() => {})
  await Promise.resolve()
  assert.equal(checks.length, 2)
  assert.equal(checks[1].signal.aborted, false)
  const active = restored.getState()
  assert.equal(active.checking, true)
  first.resolve()
  await original
  assert.equal(restored.getState(), active)
  assert.deepEqual(JSON.parse(storage.getItem(removalKey)!), attempt)
  second.resolve()
  await new Promise(resolve => setImmediate(resolve))
  assertLocked(restored, attempt)
  assert.equal(restored.getState().reconciliation, 'pending')
  assert.deepEqual(JSON.parse(storage.getItem(removalKey)!), attempt)
  assert.equal(writes.length, 1)
  unsubscribe()
})

test('neither a stale replay nor a conclusive lookup can overwrite or delete a newer removal', async t => {
  const { editor, options, writes, storage, attempt } = await lostRemoval({ idempotent: true })
  const next = createCommandEditorState({ members: ['member-2'] }, { ...options, lookup: notExecuted, apply: removal.apply })
  await next.lookup()
  await submit(next)
  const newer = next.getState().attempt!
  assert.notEqual(newer.requestId, attempt.requestId)
  assert.deepEqual(JSON.parse(storage.getItem(removalKey)!), newer)
  const save = t.mock.method(storage, 'setItem')
  const remove = t.mock.method(storage, 'removeItem')
  await editor.retry()
  assert.equal(editor.getState().outcome, 'local_refusal')
  assertLocked(editor, attempt, true)
  assert.equal(writes.length, 1)
  await editor.lookup()
  assert.equal(editor.getState().applied, true)
  assert.equal(save.mock.callCount(), 0)
  assert.equal(remove.mock.callCount(), 0)
  assert.deepEqual(JSON.parse(storage.getItem(removalKey)!), newer)
})

for (const change of [{ target: 'another' }, { attemptScope: 'another' }, { idempotent: false }]) {
  test('changing ' + Object.keys(change)[0] + ' invalidates retained confirmation, lookup and retry handlers', async t => {
    const storage = memoryStorage()
    const original = {
      ...removal, storage, attemptScope: 'owner', idempotent: true,
      apply: t.mock.fn(removal.apply), lookup: t.mock.fn(removal.lookup),
    }
    const replacement = {
      ...original, ...change,
      apply: t.mock.fn(removal.apply), lookup: t.mock.fn(removal.lookup), preview: t.mock.fn(preview),
    }
    let latest: CommandEditorOptions = original
    const approved = createBoundCommandEditor({}, original, () => latest)
    await approved.preview()
    const pending = createBoundCommandEditor({}, original, () => latest)
    await submit(pending)
    const attempt = pending.getState().attempt!
    const before = [...storage.items]
    assert.equal(before.length, 1)
    const save = t.mock.method(storage, 'setItem')
    const remove = t.mock.method(storage, 'removeItem')
    latest = replacement
    await approved.confirm()
    assert.equal(approved.getState().outcome, 'local_refusal')
    assert.equal(approved.getState().message, 'The data changed. Preview the change again.')
    await approved.preview()
    assert.equal(approved.getState().outcome, 'local_refusal')
    await pending.lookup()
    assert.equal(pending.getState().outcome, 'local_refusal')
    assert.equal(pending.getState().message, 'The data changed. Preview the change again.')
    await pending.retry()
    assert.equal(pending.getState().outcome, 'local_refusal')
    assertLocked(pending, attempt, true)
    assert.equal(original.apply.mock.callCount(), 1)
    for (const method of [original.lookup, replacement.preview, replacement.lookup, replacement.apply, save, remove]) {
      assert.equal(method.mock.callCount(), 0)
    }
    assert.deepEqual([...storage.items], before)
  })
}
