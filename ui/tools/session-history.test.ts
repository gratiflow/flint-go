import assert from 'node:assert/strict'
import { readFileSync } from 'node:fs'
import { test } from 'node:test'
import { runInNewContext } from 'node:vm'

const script = readFileSync(new URL('../src/native/session-history.js', import.meta.url), 'utf8')
const marker = 'flint:history-session:/staff/'
type TestEvent = { persisted: boolean; state?: object; stopImmediatePropagation: () => void }

function launchDocument(binding: string, storage: Map<string, string>, opts: {
  storageBlocked?: boolean; base?: string; formResponse?: boolean; module?: boolean; initialState?: object
} = {}) {
  const { storageBlocked = false, base = '/staff' } = opts
  const handlers = new Map<string, { handle: (event: TestEvent) => void; capture: boolean }>()
  const style = { value: 'block', priority: '' }
  let reloads = 0
  const replacements: string[] = []
  const moves: number[] = []
  const events: string[] = []
  const historyEvents = new EventTarget()
  const history = {
    state: opts.initialState,
    pushState(state: object) { this.state = state },
    replaceState(state: object) { this.state = state },
    go(delta: number) { moves.push(delta) },
  }
  const location = {
    pathname: base || '/', href: 'https://example.test' + (base || '/'), reload: () => reloads++,
    replace: (url: string) => replacements.push(url),
  }
  runInNewContext(script, {
    URL, CustomEvent,
    document: {
      currentScript: opts.module ? null : {
        src: 'https://example.test' + base + '/csrf-native.js',
        hasAttribute: (name: string) => name === 'data-flint-history-form-response' ? opts.formResponse
          : name === 'data-flint-history-app' && !!opts.initialState,
      },
      documentElement: { style: {
        setProperty: (_name: string, value: string, priority: string) => Object.assign(style, { value, priority }),
      } },
      querySelector: (selector: string) => ({ content: selector.includes('flint-base-path') ? base : binding }),
    },
    sessionStorage: {
      get length() { return storage.size },
      key: (index: number) => [...storage.keys()][index] ?? null,
      getItem: (name: string) => {
        if (storageBlocked) throw new Error('tab storage unavailable')
        return storage.get(name) ?? null
      },
      removeItem: (name: string) => storage.delete(name),
      setItem: (name: string, value: string) => storage.set(name, value),
    },
    window: {
      addEventListener: (name: string, handle: (event: TestEvent) => void, capture = false) => handlers.set(name, { handle, capture }),
      dispatchEvent: (event: Event) => {
        events.push(event.type)
        return historyEvents.dispatchEvent(event)
      },
      location, history, setTimeout,
    },
  })
  return {
    fire: (type: string, persisted = false, pathname = base || '/', state?: object) => {
      location.pathname = pathname
      location.href = 'https://example.test' + pathname + '?lang=ru#section'
      if (type === 'popstate') history.state = state
      let stopped = false
      handlers.get(type)?.handle({ persisted, state, stopImmediatePropagation: () => { stopped = true } })
      return stopped
    },
    captures: (type: string) => handlers.get(type)?.capture,
    style, history, moves, events, location, historyEvents,
    replacements,
    reloads: () => reloads,
  }
}

test('the first document and session changes clear Inertia keys and the matching widget return', () => {
  const storage = new Map([['historyKey', 'legacy'], ['historyIv', 'legacy'], ['host', 'keep']])
  launchDocument('first', storage)
  assert.deepEqual([...storage], [['host', 'keep'], [marker, 'first']])

  storage.set('historyKey', 'current')
  storage.set('historyIv', 'current')
  storage.set('flint:widget-return:/staff/', 'pending')
  storage.set('flint:widget-return:/other/', 'untouched')
  launchDocument('first', storage)
  assert.equal(storage.get('flint:widget-return:/staff/'), 'pending')
  assert.equal(storage.get('historyKey'), 'current')
  assert.equal(storage.get('historyIv'), 'current')
  launchDocument('next', storage)
  assert.deepEqual([...storage], [['host', 'keep'], [marker, 'next'], ['flint:widget-return:/other/', 'untouched']])
})

test('binding rotation removes command attempts only for the exact mount, including root', () => {
  const rootMarker = 'flint:history-session:/'
  const root = 'flint:command-attempt:%2F::invite'
  const staff = 'flint:command-attempt:%2Fstaff%2F:owner:remove'
  const other = 'flint:command-attempt:%2Fother%2F::invite'
  const storage = new Map([
    ['host', 'keep'], [rootMarker, 'old'], [marker, 'old'], [root, 'one'],
    [staff, 'two'], ['flint:command-attempt:%2Fstaff%2F::invite', 'three'], [other, 'four'],
  ])
  const original = [...storage]
  launchDocument('old', storage)
  assert.deepEqual([...storage], original)
  launchDocument('new-root', storage, { base: '' })
  assert.equal(storage.has(root), false)
  assert.equal(storage.get(staff), 'two')
  assert.equal(storage.get('flint:command-attempt:%2Fstaff%2F::invite'), 'three')
  storage.set(root, 'new attempt')
  launchDocument('new-staff', storage)
  assert.deepEqual([...storage], [
    ['host', 'keep'], [rootMarker, 'new-root'], [marker, 'new-staff'], [other, 'four'], [root, 'new attempt'],
  ])
})

test('the module keeps host history and storage intact, and does not install twice for independent sessions', () => {
  const storage = new Map([['historyKey', 'host-key'], ['historyIv', 'host-iv']])
  const host = launchDocument('', storage, { module: true })
  assert.equal(host.captures('popstate'), true)
  assert.equal(host.fire('popstate'), false)
  assert.equal(host.captures('pageshow'), undefined)
  assert.equal(host.reloads(), 0)
  const duplicate = launchDocument('independent', storage, { module: true })
  assert.equal(duplicate.captures('popstate'), undefined)
  assert.deepEqual([...storage], [['historyKey', 'host-key'], ['historyIv', 'host-iv']])
})

for (const binding of ['', 'bound']) {
  const login = binding ? 'independent' : 'host'
  for (const [kind, destination] of [
    ['unmarked', { host: 'return' }], ['equal-index', { host: 'return', flintHistoryPosition: 3 }],
  ] as const) {
    test(`${login} login handles an ${kind} entry without guessing a history distance`, () => {
      const storage = new Map([['historyKey', 'host-key'], ['historyIv', 'host-iv'], ['host', 'preserve'], [marker, 'bound']])
      const before = [...storage]
      const initialState = { page: 'editor', flintHistoryPosition: 3 }
      const page = launchDocument(binding, storage, { module: !binding, initialState })
      assert.equal(page.history.state, initialState)
      const original = structuredClone(destination)
      const stopped = page.fire('popstate', false, '/staff/return', destination)
      assert.equal(stopped, !!binding)
      assert.equal(page.reloads(), binding ? 1 : 0)
      assert.deepEqual(page.replacements, [])
      assert.deepEqual(page.moves, [])
      assert.deepEqual(page.events, [])
      assert.equal(page.location.href, 'https://example.test/staff/return?lang=ru#section')
      assert.equal(page.history.state, destination)
      assert.deepEqual(page.history.state, original)
      assert.deepEqual([...storage], before)
    })

    test(`${login} login cancels a pending correction on an ${kind} traversal`, t => {
      t.mock.timers.enable({ apis: ['setTimeout'] })
      const page = launchDocument(binding, new Map(), {
        module: !binding, initialState: { page: 'editor', flintHistoryPosition: 4 },
      })
      const confirm = t.mock.fn(async () => true)
      const finished: boolean[] = []
      page.historyEvents.addEventListener('flint:history-revalidate', event => {
        const { defer } = (event as CustomEvent).detail
        defer(confirm, (accepted: boolean) => finished.push(accepted))
      })
      assert.equal(page.fire('popstate', false, '/staff/3', { flintHistoryPosition: 3 }), true)
      assert.deepEqual(page.moves, [1])
      assert.deepEqual(finished, [])
      assert.equal(page.fire('popstate', false, '/staff/return', destination), !!binding)
      t.mock.timers.runAll()
      assert.deepEqual(finished, [false])
      assert.equal(confirm.mock.callCount(), 0)
      assert.deepEqual(page.moves, [1])
      assert.equal(page.reloads(), binding ? 1 : 0)
      assert.equal(page.history.state, destination)
    })
  }
}

test('host history writes preserve application state and only mark Inertia entries after a cold load', () => {
  const page = launchDocument('', new Map(), { module: true, initialState: { page: 'editor', flintHistoryPosition: 3 } })
  const host = { scroll: 40, filter: 'mine' }
  page.history.replaceState(host)
  assert.equal(page.history.state, host)
  assert.deepEqual(host, { scroll: 40, filter: 'mine' })
  page.history.pushState({ page: 'orders', filter: 'all' })
  assert.deepEqual({ ...page.history.state }, { page: 'orders', filter: 'all', flintHistoryPosition: 4 })
  page.history.pushState(host)
  assert.equal(page.history.state, host)
  assert.deepEqual(host, { scroll: 40, filter: 'mine' })
})

test('history traversal revalidates panel pages before Inertia, regardless of tab storage', () => {
  const storage = new Map<string, string>()
  const page = launchDocument('first', storage)
  storage.set('historyKey', 'current')
  assert.equal(page.captures('popstate'), true)
  assert.equal(page.fire('popstate', false, '/site'), false)
  assert.equal(page.fire('popstate', false, '/staffing'), false)
  assert.equal(page.reloads(), 0)
  assert.equal(page.fire('popstate', false, '/staff'), true)
  assert.deepEqual(page.style, { value: 'block', priority: '' })
  assert.equal(page.reloads(), 1)
  assert.equal(storage.get('historyKey'), 'current')
})

test('the root panel enforces revalidation and pages without its binding do not', () => {
  const page = launchDocument('first', new Map(), { base: '' })
  const host = launchDocument('', new Map(), { base: '' })
  assert.equal(page.fire('popstate', false, '/'), true)
  assert.equal(page.reloads(), 1)
  assert.equal(host.fire('popstate', false, '/'), false)
  assert.equal(host.reloads(), 0)
})

test('a restored document stays hidden until the server responds, even with tab storage blocked', () => {
  for (const storageBlocked of [false, true]) {
    const page = launchDocument('first', new Map(), { storageBlocked })
    assert.equal(page.captures('pageshow'), true)
    page.fire('pagehide', false)
    assert.deepEqual(page.style, { value: 'block', priority: '' })
    assert.equal(page.fire('pageshow', false), false)
    assert.equal(page.reloads(), 0)
    page.fire('pagehide', true)
    assert.deepEqual(page.style, { value: 'none', priority: 'important' })
    assert.equal(page.fire('pageshow', true), true)
    assert.deepEqual(page.style, { value: 'none', priority: 'important' })
    assert.equal(page.reloads(), 1)
  }
})

test('a restored native form response replaces its slot with a GET instead of resubmitting', () => {
  const page = launchDocument('first', new Map(), { formResponse: true })
  assert.equal(page.fire('pageshow', true, '/staff/login'), true)
  assert.equal(page.reloads(), 0)
  assert.deepEqual(page.replacements, ['https://example.test/staff/login?lang=ru'])
})
