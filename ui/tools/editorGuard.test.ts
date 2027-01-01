import assert from 'node:assert/strict'
import { readFileSync } from 'node:fs'
import test, { type TestContext } from 'node:test'
import { setImmediate } from 'node:timers/promises'
import { runInNewContext } from 'node:vm'

import { guardEditor, type DraftScope } from '../src/shared/editorGuard.ts'
import { csrfOperation } from '../src/shared/csrf.ts'
import { createEditor } from '../src/shared/editor.ts'
import { installFeedback } from '../src/shared/feedback.ts'
import { createGalleryDraftEditor } from '../src/shared/galleryEditor.ts'
import { inlineDraft, saveInline, type InlineProps } from '../src/shared/inlineEdit.ts'
import { createStandaloneForm } from '../src/shared/standaloneForm.ts'

const historyScript = readFileSync(new URL('../src/native/session-history.js', import.meta.url), 'utf8')

function browser(t: TestContext, independent = false, navigationAPI = false, initialPosition?: number) {
  class Control extends EventTarget {
    children: Control[] = []
    dataset = {}
    classList = { add() {} }
    className = ''
    textContent = ''
    open = false
    isConnected = true
    href = ''
    target = ''
    constructor(_tag: string) { super() }
    setAttribute() {}
    append(...nodes: Control[]) { this.children.push(...nodes) }
    remove() { this.isConnected = false }
    close() { this.open = false }
    showModal() { this.open = true }
    focus() { document.activeElement = this }
    closest() { return this }
    click() { this.dispatchEvent(new Event('click')) }
  }
  const trigger = new Control('button')
  const body = new Control('body')
  const document = Object.assign(new EventTarget(), {
    activeElement: trigger, body,
    currentScript: independent ? {
      src: 'https://test.local/admin/csrf-native.js',
      hasAttribute: (name: string) => name === 'data-flint-history-app',
    } : undefined,
    querySelector: (name: string) => ({ content: name.includes('flint-base-path') ? '/admin' : independent ? 'bound' : '' }),
    createElement: (tag: string) => new Control(tag),
    createElementNS: (_namespace: string, tag: string) => new Control(tag),
  })
  class ExitForm extends Control {
    action = 'https://test.local/admin/logout'
    method = 'post'
    hasAttribute(name: string) { return name === 'data-flint-exit' }
    requestSubmit(submitter: Control) {
      const event = Object.assign(new Event('submit', { cancelable: true }), { submitter })
      Object.defineProperty(event, 'target', { value: this })
      return document.dispatchEvent(event)
    }
  }
  const visits: string[] = []
  const targets: [string, boolean][] = []
  const unloads: boolean[] = []
  let cursor = initialPosition ?? 0
  const moves: number[] = []
  const deltas: number[] = []
  const location = Object.assign(new URL('https://test.local/admin/' + cursor), {
    reload() { unloads.push(canUnload()) },
    assign(url: string) {
      unloads.push(canUnload())
      visits.push(new URL(url).pathname)
    },
  })
  const navigation = navigationAPI ? Object.assign(new EventTarget(), {
    currentEntry: { key: String(cursor) },
    traverseTo(key: string) {
      moves.push(Number(key))
      return { finished: Promise.resolve() }
    },
  }) : undefined
  const window = Object.assign(new EventTarget(), {
    location, navigation, setTimeout, history: {
      state: initialPosition === undefined ? undefined : { page: 'editor', flintHistoryPosition: initialPosition },
      pushState() {},
      replaceState(_state: unknown, _title: string, url: string) {
        const from = { url: location.href }
        location.href = new URL(url, location).href
        navigation?.dispatchEvent(Object.assign(new Event('currententrychange'), { from, navigationType: 'replace' }))
      },
      go(delta: number) {
        deltas.push(delta)
        moves.push(cursor + delta)
      },
    },
  })
  function canUnload() {
    return window.dispatchEvent(new Event('beforeunload', { cancelable: true }))
  }
  t.after(() => dispose())
  for (const [name, value] of Object.entries({ window, document, Element: Control, HTMLElement: Control, HTMLFormElement: ExitForm })) {
    const original = Object.getOwnPropertyDescriptor(globalThis, name)
    Object.defineProperty(globalThis, name, { configurable: true, value })
    t.after(() => {
      if (original) Object.defineProperty(globalThis, name, original)
      else Reflect.deleteProperty(globalThis, name)
    })
  }
  runInNewContext(historyScript, { window, document, URL, CustomEvent })
  window.addEventListener('popstate', () => visits.push(location.pathname))

  function traverse(index: number) {
    if (navigation) {
      navigation.dispatchEvent(Object.assign(new Event('navigate'), { navigationType: 'traverse', destination: { sameDocument: true } }))
      navigation.currentEntry = { key: String(index) }
    }
    cursor = index
    location.pathname = '/admin/' + index
    window.history.state = { page: 'editor', flintHistoryPosition: index }
    const event = Object.assign(new Event('popstate'), { state: window.history.state })
    window.dispatchEvent(event)
  }
  function nextMove(expected: number) {
    assert.equal(moves.shift(), expected)
    traverse(expected)
  }

  type Visit = {
    method: string, url: URL,
    headers: Record<string, string>, replace?: boolean, onSuccess?: (page: object) => void, onBeforeUpdate?: () => void,
    onStart?: (visit: Visit) => void, onFinish?: (visit: Visit) => void, onCancel?: () => void,
  }
  type Handler = (event: { defaultPrevented: boolean, detail: { visit: Visit } }) => unknown
  const before = new Set<Handler>()
  let veto = false
  let hold = false
  let running: Visit | undefined
  function visit(path: string | URL, options: Partial<Visit> & Record<string, unknown> = {}) {
    const visit = { method: 'get', headers: {}, only: [], ...options, url: new URL(path, location) }
    const event = { defaultPrevented: false, detail: { visit } }
    for (const handler of before) {
      if (handler(event) === false) return false
    }
    if (veto) {
      event.defaultPrevented = true
      return false
    }
    visits.push(visit.url.pathname)
    targets.push([visit.url.pathname + visit.url.search, !!visit.replace])
    visit.onStart?.(visit)
    if (hold) running = visit
    else visit.onFinish?.(visit)
    return true
  }
  function finishVisit(cancelled: boolean) {
    assert.ok(running)
    if (cancelled) running.onCancel?.()
    else running.onFinish?.(running)
    running = undefined
    hold = false
  }
  function succeedVisit(page: object) {
    assert.ok(running)
    const visit = running
    running = undefined
    hold = false
    const formId = visit.headers['X-Flint-Form-Id']
    visit.onBeforeUpdate?.()
    visit.onSuccess?.({ ...page, flash: { flintForm: { formId, success: true } } })
    visit.onFinish?.(visit)
  }
  const router = {
    on(name: string, handler: Handler) {
      if (name === 'before') before.add(handler)
      return () => before.delete(handler)
    },
    visit,
  } as unknown as Parameters<typeof guardEditor>[0]
  const dispose = installFeedback(router, text => text)
  function register(options: DraftScope = {}) {
    const release = guardEditor(router, options)
    t.after(release)
    return release
  }
  function buttons() {
    const open = body.children.filter(node => node.open)
    assert.equal(open.length, 1)
    return open[0].children.find(node => node.className === 'flint-confirm-controls')!.children
  }
  function choose(label: string) {
    const button = buttons().find(node => node.textContent === label)
    assert.ok(button, label)
    button.click()
  }
  function exit(path: string) {
    const link = new Control('a')
    link.href = new URL(path, location).href
    const event = Object.assign(new Event('click', { cancelable: true }), { button: 0 })
    Object.defineProperty(event, 'target', { value: link })
    return document.dispatchEvent(event)
  }
  return {
    visit, visits, router, register, trigger, document, window, canUnload, unloads, exit, before, buttons, choose,
    holdVisit: () => { hold = true }, finishVisit, succeedVisit, targets,
    traverse, nextMove, moves, deltas, form: new ExitForm('form'), veto: (enabled: boolean) => { veto = enabled },
  }
}

for (const navigation of [true, false]) {
  test('replacing a history entry invalidates late CSRF recovery only when its address changes (Navigation API ' + navigation + ')', t => {
    const { window } = browser(t, true, navigation)
    const headers: Record<string, string> = {
      'X-Flint-CSRF-Recovery': 'same-session',
      'X-Flint-CSRF-Mismatch': '1',
      'X-Flint-CSRF-Token': 'next',
    }
    const same = csrfOperation('/admin/save')
    window.history.replaceState({}, '', '/admin/0')
    assert.ok(same.recover(419, name => headers[name]))
    const old = csrfOperation('/admin/save')
    window.history.replaceState({}, '', '/admin/other')
    window.history.replaceState({}, '', '/admin/0')
    assert.equal(old.recover(419, name => headers[name]), undefined)
  })
}

test('standard guards share one dialog, keep form exceptions, and ask again after a host veto', async t => {
  const page = browser(t)
  const parent = page.register()
  const child = page.register()
  assert.equal(page.before.size, 1)
  assert.equal(page.canUnload(), false)
  const submit = () => page.visit('/admin/write', {
    method: 'post', headers: { 'X-Flint-Form': '1', 'X-Flint-Form-Id': 'own' },
  })
  assert.equal(submit(), false)
  assert.equal(parent.startForm('own', submit), false)
  child.sync(false)
  assert.equal(parent.startForm('wrong', submit), false)
  assert.equal(parent.startForm('own', submit), true)
  child.sync(true)
  assert.equal(page.visit('/admin/0', { preserveState: true, async: true }), true)
  assert.equal(page.visit('/admin/0', { preserveState: true, only: ['staff'] }), true)
  assert.equal(page.visit('/admin/new'), false)
  page.veto(true)
  await setImmediate()
  assert.deepEqual(page.buttons().map(node => node.textContent), ['Cancel', 'Discard changes'])
  page.choose('Discard changes')
  await setImmediate()
  assert.equal(page.canUnload(), false)
  assert.deepEqual(page.visits, ['/admin/write', '/admin/0', '/admin/0'])
  page.veto(false)
  assert.equal(page.visit('/admin/new'), false)
  await setImmediate()
  page.choose('Discard changes')
  await setImmediate()
  assert.deepEqual(page.visits.slice(3), ['/admin/new'])
  child()
  assert.equal(page.canUnload(), false)
  parent()
  assert.equal(page.canUnload(), true)
  assert.equal(page.before.size, 0)
})

test('local decisions are exclusive and independent of the parent, including cancellation and focus', async t => {
  const page = browser(t)
  const parent = page.register({ beforeLeave: () => false })
  let saves = 0
  const child = page.register({ save: () => { saves++; return true } })
  const first = child.requestLeave()
  assert.equal(await child.requestLeave(), false)
  assert.equal(page.visit('/admin/new'), false)
  await setImmediate()
  assert.equal(page.document.activeElement.textContent, 'Stay')
  page.choose('Stay')
  assert.equal(await first, false)
  assert.equal(page.document.activeElement, page.trigger)
  const second = child.requestLeave()
  await setImmediate()
  page.choose('Leave without saving')
  assert.equal(await second, true)
  assert.equal(saves, 0)
  const third = child.requestLeave()
  await setImmediate()
  page.choose('Save and leave')
  assert.equal(await third, true)
  assert.equal(saves, 1)
  child()
  assert.equal(await child.requestLeave(), false)
  assert.equal(await parent.requestLeave(), false)
  assert.deepEqual(page.visits, [])
  assert.equal(page.canUnload(), false)
})

test('a write only resumes the original visit on true and cannot overwrite later input', async t => {
  const page = browser(t)
  let revision = 0
  let saves = 0
  let result = Promise.withResolvers<boolean>()
  const guard = page.register({
    save() { saves++; return result.promise },
    revision: () => revision,
  })
  for (const scenario of ['cancel', 'exception', 'stale', 'new draft', 'success']) {
    assert.equal(page.visit('/admin/first'), false)
    await setImmediate()
    page.choose('Save and leave')
    await setImmediate()
    assert.equal(page.visit('/admin/second'), false)
    assert.equal(await guard.requestLeave(), false)
    if (scenario === 'stale') revision++
    if (scenario === 'new draft') {
      guard.sync(false)
      guard.sync(true)
    }
    if (scenario === 'success') {
      revision++
      guard.sync(false)
      assert.equal(page.visit('/admin/third'), false)
    }
    if (scenario === 'exception') result.reject(new Error('write failed'))
    else result.resolve(scenario !== 'cancel')
    await setImmediate()
    assert.deepEqual(page.visits, scenario === 'success' ? ['/admin/first'] : [])
    result = Promise.withResolvers<boolean>()
  }
  assert.equal(saves, 5)
  assert.equal(page.canUnload(), true)
  assert.deepEqual(await Promise.all([guard.requestLeave(), guard.requestLeave()]), [true, false])
})

test('revision, disposal and a newly dirty editor invalidate pending decisions before saving', async t => {
  const page = browser(t)
  let revision = 0
  let saves = 0
  const guard = page.register({ revision: () => revision, save() { saves++; return true } })
  const local = guard.requestLeave()
  await setImmediate()
  revision++
  page.choose('Save and leave')
  assert.equal(await local, false)
  assert.equal(page.visit('/admin/away'), false)
  await setImmediate()
  const another = page.register()
  page.choose('Save and leave')
  await setImmediate()
  assert.equal(saves, 0)
  assert.deepEqual(page.visits, [])
  another()
  const pending = guard.requestLeave()
  await setImmediate()
  guard()
  assert.equal(await pending, false)
  assert.equal(page.document.body.children.some(node => node.open), false)
  assert.equal(page.canUnload(), true)
})

test('only an explicit shared handler can save multiple drafts and partial success never continues', async t => {
  const page = browser(t)
  let individual = 0
  let aggregate = 0
  let accepted = false
  const save = () => { individual++; return true }
  const saveAll = () => { aggregate++; return accepted }
  const first = page.register({ save, saveAll })
  const second = page.register({ save })
  assert.equal(page.visit('/admin/away'), false)
  await setImmediate()
  assert.deepEqual(page.buttons().map(node => node.textContent), ['Cancel', 'Discard changes'])
  page.choose('Cancel')
  await setImmediate()
  second.sync(true, { save, saveAll })
  for (accepted of [false, true]) {
    assert.equal(page.visit('/admin/away'), false)
    await setImmediate()
    page.choose('Save all and leave')
    await setImmediate()
    assert.deepEqual(page.visits, accepted ? ['/admin/away'] : [])
  }
  assert.equal(aggregate, 2)
  assert.equal(individual, 0)
  const local = first.requestLeave()
  await setImmediate()
  page.choose('Save and leave')
  assert.equal(await local, true)
  assert.equal(aggregate, 2)
  assert.equal(individual, 1)
})

test('custom decisions require true and keep applies only to the editor owning it', async t => {
  const page = browser(t)
  const contexts: string[] = []
  const answer = Promise.withResolvers<boolean>()
  const guard = page.register({
    keep: url => url.pathname === '/admin/kept',
    beforeLeave(context) {
      contexts.push([context.kind, context.url?.pathname, context.method].join(' '))
      return answer.promise
    },
  })
  assert.equal(page.visit('/admin/kept'), true)
  const other = page.register({ beforeLeave: () => false })
  assert.equal(page.visit('/admin/kept'), false)
  await setImmediate()
  assert.deepEqual(contexts, [])
  other()
  assert.equal(page.visit('/admin/first'), false)
  assert.equal(page.visit('/admin/kept'), false)
  assert.equal(page.exit('/outside'), false)
  answer.resolve(true)
  await setImmediate()
  assert.deepEqual(contexts, ['visit /admin/first get'])
  assert.deepEqual(page.visits, ['/admin/kept', '/admin/first'])
  for (const beforeLeave of [() => false, () => { throw Error() }, async () => { throw Error() }, () => 'yes' as unknown as true]) {
    guard.sync(true, { beforeLeave })
    assert.equal(await guard.requestLeave(), false)
  }
  guard.sync(true, { beforeLeave: () => true })
  assert.equal(await guard.requestLeave(), true)
  const stale = Promise.withResolvers<boolean>()
  guard.sync(true, { beforeLeave: () => stale.promise })
  const pending = guard.requestLeave()
  guard()
  assert.equal(await pending, false)
  stale.resolve(true)
})

test('native exit decisions stay scoped to the first URL and cannot disable unrelated unload warnings', async t => {
  const page = browser(t)
  const answer = Promise.withResolvers<boolean>()
  const targets: string[] = []
  page.register({
    beforeLeave(context) {
      targets.push(context.kind + ' ' + context.url?.pathname)
      return answer.promise
    },
  })
  assert.equal(page.exit('/outside'), false)
  assert.equal(page.exit('/second'), false)
  assert.equal(page.canUnload(), false)
  answer.resolve(true)
  await setImmediate()
  assert.deepEqual(page.visits, ['/outside'])
  assert.deepEqual(page.unloads, [true])
  assert.deepEqual(targets, ['exit /outside'])
  assert.equal(page.canUnload(), false)
})

test('a native exit form retains the submitter and respects a host veto on the resumed submit', async t => {
  const page = browser(t)
  const submissions: unknown[] = []
  const permissions: boolean[] = []
  let veto = true
  page.register({ beforeLeave: context => context.kind === 'exit' && context.method === 'post' })
  page.document.addEventListener('submit', event => {
    if (event.defaultPrevented) return
    submissions.push((event as SubmitEvent).submitter)
    if (veto) event.preventDefault()
    queueMicrotask(() => permissions.push(page.canUnload()))
  })
  for (veto of [true, false]) {
    assert.equal(page.form.requestSubmit(page.trigger), false)
    assert.equal(page.form.requestSubmit(page.trigger), false)
    await setImmediate()
    assert.equal(permissions.at(-1), !veto)
    assert.equal(page.canUnload(), false)
  }
  assert.deepEqual(submissions, [page.trigger, page.trigger])
})

test('an earlier history decision cannot outlive changes during another listener’s decision', async t => {
  const page = browser(t)
  let revision = 0
  const external = Promise.withResolvers<boolean>()
  page.register({ beforeLeave: () => true, revision: () => revision })
  page.window.addEventListener('flint:history-revalidate', event => {
    ;(event as CustomEvent).detail.defer(() => external.promise)
  })
  page.traverse(-1)
  page.nextMove(0)
  await setImmediate()
  revision++
  external.resolve(true)
  await setImmediate()
  assert.deepEqual(page.moves, [])
  assert.equal(page.canUnload(), false)
})

for (const independent of [false, true]) {
  const session = independent ? 'independent' : 'host'
  test(session + ' cold Back restores entry 3 and keeps a single draft dialog through repeated Back and Forward', async t => {
    t.mock.timers.enable({ apis: ['setTimeout'] })
    const page = browser(t, independent, false, 3)
    const editor = createStandaloneForm({
      title: 'Post', method: 'PATCH', url: '/admin/posts/3', submit: 'Save',
      fields: [{ key: 'title', label: 'Title', kind: 'text' }], values: { title: 'Original' },
    })
    editor.change('title', 'Unsaved')
    page.register({ revision: editor.getState })
    const source = page.window.location.href
    page.traverse(2)
    assert.deepEqual(page.deltas, [1])
    assert.equal(page.document.body.children.some(node => node.open), false)
    page.nextMove(3)
    await setImmediate()
    const cancel = page.buttons()[0]
    assert.equal(cancel.textContent, 'Cancel')
    for (const index of [2, 4]) {
      page.traverse(index)
      page.nextMove(3)
      await setImmediate()
      assert.equal(page.buttons()[0], cancel)
      assert.equal(page.window.location.href, source)
    }
    page.choose('Cancel')
    await setImmediate()
    t.mock.timers.runAll()
    assert.deepEqual(page.deltas, [1, 1, -1])
    assert.deepEqual(page.moves, [])
    assert.deepEqual(page.visits, [])
    assert.deepEqual(page.unloads, [])
    assert.equal(page.window.location.href, 'https://test.local/admin/3')
    assert.equal(page.window.history.state?.flintHistoryPosition, 3)
    assert.equal(editor.getState().dirty, true)
    assert.equal(editor.getState().values.title, 'Unsaved')
    assert.equal(page.canUnload(), false)
    assert.equal(page.document.body.children.some(node => node.open), false)
  })

  test(session + ' late consent for an earlier revision cannot discard edits, fresh consent can leave', async t => {
    t.mock.timers.enable({ apis: ['setTimeout'] })
    const page = browser(t, independent, false, 3)
    let revision = 'first draft'
    const decision = Promise.withResolvers<boolean>()
    const approvals: string[] = []
    page.register({
      revision: () => revision,
      beforeLeave() {
        approvals.push(revision)
        return approvals.length === 1 ? decision.promise : true
      },
    })
    page.traverse(2)
    page.nextMove(3)
    assert.deepEqual(approvals, ['first draft'])
    revision = 'edited during approval'
    decision.resolve(true)
    await setImmediate()
    assert.deepEqual(page.moves, [])
    assert.deepEqual(page.visits, [])
    assert.deepEqual(page.unloads, [])
    assert.equal(page.window.location.pathname, '/admin/3')
    assert.equal(page.canUnload(), false)

    page.traverse(2)
    page.nextMove(3)
    await setImmediate()
    assert.deepEqual(approvals, ['first draft', 'edited during approval'])
    page.nextMove(2)
    t.mock.timers.runAll()
    assert.deepEqual(page.deltas, [1, 1, -1])
    assert.equal(page.window.location.pathname, '/admin/2')
    assert.deepEqual(page.visits, independent ? [] : ['/admin/2'])
    assert.deepEqual(page.unloads, independent ? [true] : [])
  })

  test(session + ' Back reserves its destination before the correction, and Forward waits for confirmation', async t => {
    const page = browser(t, independent)
    const targets: string[] = []
    const answer = Promise.withResolvers<boolean>()
    page.register({
      beforeLeave(context) {
        targets.push(context.kind + ' ' + context.url?.pathname)
        return answer.promise
      },
    })
    page.traverse(-1)
    assert.equal(page.visit('/admin/second'), false)
    page.nextMove(0)
    assert.deepEqual(targets, ['history /admin/-1'])
    page.traverse(-2)
    answer.resolve(true)
    await setImmediate()
    assert.deepEqual(page.moves, [0])
    page.nextMove(0)
    await setImmediate()
    assert.equal(page.visit('/admin/third'), false)
    page.nextMove(-1)
    assert.deepEqual(page.unloads, independent ? [true] : [])
    assert.deepEqual(page.visits, independent ? [] : ['/admin/-1'])
    assert.equal(page.canUnload(), false)
    page.traverse(0)
    page.nextMove(-1)
    await setImmediate()
    page.nextMove(0)
    assert.deepEqual(targets, ['history /admin/-1', 'history /admin/0'])
    assert.deepEqual(page.unloads, independent ? [true, true] : [])
    assert.deepEqual(page.visits, independent ? [] : ['/admin/-1', '/admin/0'])
  })

  test(session + ' Back during an async link decision restores the source before resuming the first visit', async t => {
    const page = browser(t, independent)
    let decisions = 0
    const answer = Promise.withResolvers<boolean>()
    page.register({ beforeLeave() { decisions++; return answer.promise } })
    assert.equal(page.visit('/admin/first'), false)
    page.traverse(-1)
    answer.resolve(true)
    await setImmediate()
    assert.deepEqual(page.visits, [])
    page.nextMove(0)
    await setImmediate()
    assert.deepEqual(page.visits, ['/admin/first'])
    assert.deepEqual(page.unloads, [])
    assert.deepEqual(page.moves, [])
    assert.equal(decisions, 1)
    assert.equal(page.canUnload(), false)
  })

  test(session + ' history veto after draft consent preserves the draft and native warning', async t => {
    const page = browser(t, independent)
    page.register({ beforeLeave: () => true })
    page.window.addEventListener('flint:history-revalidate', event => {
      ;(event as CustomEvent).detail.defer(async () => false)
    })
    page.traverse(-1)
    page.nextMove(0)
    await setImmediate()
    assert.deepEqual(page.moves, [])
    assert.deepEqual(page.visits, [])
    assert.deepEqual(page.unloads, [])
    assert.equal(page.canUnload(), false)
  })
}

test('a kept sibling does not turn a single editor save into an aggregate write', async t => {
  const page = browser(t)
  const writes: string[] = []
  const saveAll = () => { writes.push('all'); return true }
  page.register({ saveAll, keep: url => url.pathname === '/admin/kept' })
  page.register({ saveAll, save() { writes.push('one'); return true } })
  assert.equal(page.visit('/admin/kept'), false)
  await setImmediate()
  page.choose('Save and leave')
  await setImmediate()
  assert.deepEqual(writes, ['one'])
  assert.deepEqual(page.visits, ['/admin/kept'])
})

for (const cancel of [false, true]) {
  test('an accepted visit stays exclusive until ' + (cancel ? 'cancel' : 'finish') + ' and preserves callbacks', async t => {
    const page = browser(t)
    const calls: string[] = []
    const guard = page.register({ beforeLeave() { calls.push('decision'); return true } })
    page.holdVisit()
    assert.equal(page.visit('/admin/first', {
      onStart() { calls.push('start') },
      onCancel() { calls.push('cancel') },
      onFinish() { calls.push('finish') },
    }), false)
    await setImmediate()
    assert.deepEqual(page.visits, ['/admin/first'])
    assert.equal(page.visit('/admin/first'), false)
    assert.equal(await guard.requestLeave(), false)
    await setImmediate()
    assert.deepEqual(page.visits, ['/admin/first'])
    page.finishVisit(cancel)
    assert.deepEqual(calls, cancel ? ['decision', 'start', 'cancel'] : ['decision', 'start', 'finish'])
    assert.equal(page.visit('/admin/next'), false)
    await setImmediate()
    assert.deepEqual(page.visits, ['/admin/first', '/admin/next'])
  })
}

for (const independent of [false, true]) {
  const session = independent ? 'independent' : 'host'
  test(session + ' standalone save during Back keeps the confirmed write and the first visit', async t => {
    const page = browser(t, independent)
    const result = Promise.withResolvers<Response>()
    let writes = 0
    const editor = createStandaloneForm({
      title: 'Post', method: 'POST', url: '/admin/posts', submit: 'Save',
      fields: [{ key: 'title', label: 'Title', kind: 'text' }], values: { title: '' },
    }, async () => {
      writes++
      return { response: await result.promise }
    })
    editor.change('title', 'First')
    const guard = page.register({
      revision: editor.getState,
      get save() { return editor.getState().canSave ? editor.saveForLeave : undefined },
    })
    t.after(editor.subscribe(() => guard.sync(editor.getState().dirty || editor.getState().busy)))
    page.holdVisit()
    assert.equal(page.visit('/admin/first'), false)
    await setImmediate()
    page.choose('Save and leave')
    await setImmediate()
    assert.equal(writes, 1)
    page.traverse(-1)
    result.resolve(new Response(null, { status: 204 }))
    await setImmediate()
    assert.deepEqual(page.visits, [])
    page.nextMove(0)
    await setImmediate()
    assert.equal(editor.getState().saved, true)
    assert.equal(editor.getState().dirty, false)
    assert.equal(editor.getState().canSave, false)
    assert.deepEqual(page.visits, ['/admin/first'])
    assert.equal(page.visit('/admin/first'), false)
    page.finishVisit(false)
    assert.equal(await editor.saveForLeave(), false)
    assert.deepEqual(page.visits, ['/admin/first'])
    assert.equal(writes, 1)
    assert.deepEqual(page.unloads, [])
  })

  for (const change of ['draft', 'URL', 'Navigation API URL', 'unchanged URL']) {
    test(session + ' checks the ' + change + ' again when the last approved popstate arrives', async t => {
      const page = browser(t, independent, change === 'Navigation API URL' || change === 'unchanged URL')
      let revision = 0
      page.register({ revision: () => revision, beforeLeave: () => true })
      page.traverse(-1)
      page.nextMove(0)
      await setImmediate()
      if (change === 'unchanged URL') {
        page.window.history.replaceState({}, '', '/admin/0')
        page.nextMove(-1)
        assert.deepEqual(page.visits, independent ? [] : ['/admin/-1'])
        assert.deepEqual(page.unloads, independent ? [true] : [])
        return
      }
      if (change === 'draft') revision++
      else page.window.history.replaceState({}, '', '/admin/replaced')
      page.nextMove(-1)
      assert.deepEqual(page.visits, [])
      assert.deepEqual(page.unloads, [])
      page.nextMove(0)
      await setImmediate()
      assert.equal(page.canUnload(), false)
      assert.deepEqual(page.moves, [])
    })
  }
}

for (const kind of ['crud', 'inline']) {
  test(kind + ' recognizes the write response while the address bar is being restored', async t => {
    const page = browser(t)
    const result = Promise.withResolvers<Response>()
    const send = t.mock.method(globalThis, 'fetch', () => result.promise)
    if (kind === 'crud') {
      const editor = createEditor({
        resource: { key: 'posts', title: 'Posts', url: '/admin/posts', fields: [], canCreate: true },
        mode: 'create', submitUrl: '/admin/posts',
      }, () => assert.fail('the original visit owns navigation'), page.router)
      t.after(editor.subscribe(() => {}))
      editor.set('title', 'First')
    } else {
      const props: InlineProps = {
        row: { id: '2', inlineUrl: '/admin/posts/2', revision: '4', values: {}, inlineValues: { title: '' } },
        field: { key: 'title', label: 'Title', kind: 'text', read: true, create: true,
          update: true, nullable: true, required: false, filter: false },
      }
      const draft = { ...inlineDraft(props), value: 'First' }
      page.register({ async save() {
        const outcome = await saveInline(props, draft)
        return typeof outcome === 'object' && outcome.saved
      } })
    }
    assert.equal(page.visit('/admin/first'), false)
    await setImmediate()
    page.choose('Save and leave')
    await setImmediate()
    assert.equal(send.mock.callCount(), 1)
    page.traverse(-1)
    result.resolve(Response.json({ location: '/admin/posts' }))
    await setImmediate()
    page.nextMove(0)
    await setImmediate()
    assert.deepEqual(page.visits, ['/admin/first'])
    assert.equal(send.mock.callCount(), 1)
  })
}

test('history accepts a clean save revision but rejects a later record replacement before the final popstate', async t => {
  const page = browser(t)
  let revision = 0
  const guard = page.register({
    revision: () => revision,
    save() {
      revision++
      guard.sync(false)
      return true
    },
  })
  page.traverse(-1)
  page.nextMove(0)
  await setImmediate()
  page.choose('Save and leave')
  await setImmediate()
  assert.equal(revision, 1)
  revision++
  page.nextMove(-1)
  page.nextMove(0)
  assert.deepEqual(page.visits, [])
  assert.equal(page.canUnload(), true)
})

for (const navigation of [false, true]) {
  for (const early of [false, true]) {
    test('ordinary standalone save settles ' + (early ? 'before' : 'after') +
        ' Back restores the address (' + (navigation ? 'Navigation API' : 'history.go') + ')', async t => {
      const page = browser(t, false, navigation)
      const reply = Promise.withResolvers<Response>()
      let writes = 0
      const editor = createStandaloneForm({
        title: 'Post', method: 'POST', url: '/admin/posts', submit: 'Save',
        back: { title: 'Posts', url: '/admin/posts' },
        fields: [{ key: 'title', label: 'Title', kind: 'text' }], values: { title: '' },
      }, async () => {
        writes++
        return { response: await reply.promise }
      })
      editor.change('title', 'First')
      const guard = page.register({
        revision: editor.getState,
        get save() { return editor.getState().canSave ? editor.saveForLeave : undefined },
      })
      t.after(editor.subscribe(() => guard.sync(editor.getState().dirty || editor.getState().busy)))
      const save = editor.submit()
      assert.equal(writes, 1)
      page.traverse(-1)
      if (!early) {
        page.nextMove(0)
        await setImmediate()
        assert.deepEqual(page.buttons().map(node => node.textContent), ['Cancel', 'Discard changes'])
      }
      reply.resolve(new Response(null, { status: 204 }))
      assert.equal(await save, true)
      page.holdVisit()
      const returning = editor.leave(page.router, 'en')
      if (early) {
        assert.deepEqual(page.targets, [])
        page.nextMove(0)
      }
      await setImmediate()
      assert.deepEqual(page.targets, [['/admin/posts', true]])
      page.succeedVisit({})
      await returning
      assert.equal(editor.getState().retryReturn, false)
      assert.equal(editor.getState().dirty, false)
      assert.equal(editor.getState().canSave, false)
      assert.equal(editor.getState().saved, true)
      assert.equal(editor.getState().returnAfterSave, true)
      assert.equal(page.document.body.children.some(node => node.open), false)
      assert.equal(await editor.saveForLeave(), false)
      assert.equal(writes, 1)
      assert.deepEqual(page.moves, [])
      assert.equal(page.canUnload(), true)
    })
  }
}

for (const independent of [false, true]) {
  for (const navigation of [false, true]) {
    test((independent ? 'independent' : 'host') + ' JSON save waits for Back to restore the address (' +
        (navigation ? 'Navigation API' : 'history.go') + ')', async t => {
      const page = browser(t, independent, navigation)
      const reply = Promise.withResolvers<Response>()
      const send = t.mock.method(globalThis, 'fetch', (_url: string, init: RequestInit) => {
        assert.equal(init.method, 'POST')
        return reply.promise
      })
      const editor = createEditor({
        resource: { key: 'posts', title: 'Posts', url: '/admin/posts', fields: [], canCreate: true },
        mode: 'create', submitUrl: '/admin/posts', nativeForms: false, backUrl: '/admin/posts',
      }, () => assert.fail('the destination is the parent list'), page.router)
      t.after(editor.subscribe(() => {}))
      editor.set('title', 'First')
      const save = editor.submit('save')
      assert.equal(send.mock.callCount(), 1)
      page.traverse(-1)
      reply.resolve(Response.json({ location: '/admin/posts' }))
      await setImmediate()
      assert.equal(editor.getState().committed, true)
      assert.equal(page.window.location.pathname, '/admin/-1')
      assert.deepEqual(page.moves, [0])
      const premature = [...page.visits]
      page.nextMove(0)
      await save
      assert.deepEqual(premature, [])
      assert.equal(page.window.location.pathname, '/admin/0')
      assert.deepEqual(page.visits, ['/admin/posts'])
      assert.deepEqual(page.unloads, [])
      await editor.submit('save')
      assert.equal(send.mock.callCount(), 1)
    })
  }
}

test('a completed JSON save does not redirect an editor that unmounted during history correction', async t => {
  const page = browser(t)
  const reply = Promise.withResolvers<Response>()
  const send = t.mock.method(globalThis, 'fetch', () => reply.promise)
  const editor = createEditor({
    resource: { key: 'posts', title: 'Posts', url: '/admin/posts', fields: [], canCreate: true },
    mode: 'create', submitUrl: '/admin/posts', nativeForms: false,
  }, page.visit, page.router)
  const unmount = editor.subscribe(() => {})
  editor.set('title', 'First')
  const save = editor.submit('save')
  page.traverse(-1)
  reply.resolve(Response.json({ location: '/admin/posts' }))
  await setImmediate()
  assert.equal(editor.getState().committed, true)
  unmount()
  page.nextMove(0)
  await save
  assert.deepEqual(page.visits, [])
  assert.equal(send.mock.callCount(), 1)
})

function reorderedGallery(t: TestContext, page: ReturnType<typeof browser>, draftGroup: ReturnType<typeof createEditor>['draftGroup']) {
  const initial = {
    field: 'gallery', revision: '1', minItems: 0, maxItems: 5, canSave: true, canDelete: true,
    allowCover: true, canUpload: false, loadUrl: '/admin/gallery', saveUrl: '/admin/gallery',
    items: ['a', 'b'].map((id, i) => ({
      id, revision: '1', label: id, mime: 'image/png', kind: 'image' as const, position: i + 1, cover: !i,
    })),
  }
  const gallery = createGalleryDraftEditor(initial, {
    saveGallery: async () => ({
      status: 200, data: { gallery: { ...initial, revision: '2', items: [...initial.items].reverse() } },
    }),
  }, draftGroup)
  t.after(gallery.dispose)
  const guard = page.register({
    draftGroup, revision: gallery.getState, get save() { return gallery.saveForLeave },
    active: () => gallery.getState().dirty || gallery.getState().write.busy,
  })
  t.after(gallery.subscribe(() => guard.sync()))
  gallery.moveItem(1, 0)
  assert.equal(gallery.getState().dirty, true)
  return gallery
}

async function saveWithDirtyGallery(t: TestContext, nativeForms: boolean) {
  const page = browser(t)
  const send = t.mock.method(globalThis, 'fetch', async (_url: string, _init: RequestInit) =>
    Response.json({ location: '/admin/posts' }))
  const editor = createEditor({
    resource: { key: 'posts', title: 'Posts', url: '/admin/posts', fields: [], canCreate: true },
    mode: 'edit', submitUrl: '/admin/posts/2', backUrl: '/admin/posts', nativeForms,
    record: { id: '2', revision: '1', values: { title: 'Before' } },
  }, () => assert.fail('native redirects belong to Inertia'), page.router)
  t.after(editor.subscribe(() => {}))
  editor.set('title', 'After')
  const gallery = reorderedGallery(t, page, editor.draftGroup)
  await editor.submit('save')
  assert.equal(send.mock.callCount(), 0)
  assert.deepEqual(page.visits, [])
  assert.equal(page.document.body.children.some(node => node.open), false)
  assert.equal(!!editor.getState().committed, false)
  assert.equal(editor.getState().busy, false)
  assert.equal(editor.getState().values.title, 'After')
  assert.ok(editor.getState().message)
  assert.equal(gallery.getState().items[0].id, 'b')
  assert.equal(gallery.getState().dirty, true)
  gallery.discard()
  assert.equal(gallery.getState().dirty, false)
  return { page, editor, send }
}

test('a native parent save cannot abandon a reordered gallery, and still awaits its own Inertia result', async t => {
  const { page, editor } = await saveWithDirtyGallery(t, true)
  page.holdVisit()
  const pending = editor.submit('save')
  await setImmediate()
  assert.equal(editor.getState().busy, true)
  assert.equal(editor.shouldGuardExit(), true)
  assert.deepEqual(page.visits, ['/admin/posts/2'])
  page.succeedVisit({})
  await pending
  assert.equal(editor.getState().committed, true)
  assert.equal(editor.shouldGuardExit(), false)
  assert.equal(page.canUnload(), true)
})

test('a JSON parent save stops before PATCH with a reordered gallery and can retry once clean', async t => {
  const { page, editor, send } = await saveWithDirtyGallery(t, false)
  await editor.submit('save')
  assert.equal(send.mock.callCount(), 1)
  assert.equal(send.mock.calls[0].arguments[1].method, 'PATCH')
  assert.deepEqual(page.visits, ['/admin/posts'])
  assert.equal(editor.getState().committed, true)
  assert.equal(page.canUnload(), true)
})

function nestedRecord(t: TestContext, page?: ReturnType<typeof browser>, revision = '1') {
  const events: string[] = []
  const child = createEditor({
    resource: { key: 'tags', title: 'Tags', url: '/admin/tags', fields: [], canCreate: true },
    mode: 'edit', submitUrl: '/admin/posts/2/relations/tags/records/4', nativeForms: false,
    record: { id: '4', revision, values: { title: 'Before' } },
    galleries: { gallery: { field: 'gallery', revision, items: [], saveUrl: '/admin/gallery' } },
  }, () => assert.fail('unexpected redirect'), page?.router, {
    saved: () => events.push('saved'), dismiss: () => events.push('dismissed'),
  })
  const release = child.subscribe(() => {})
  t.after(release)
  return { child, events, release }
}

test('a nested save waits for its own gallery but leaves a dirty outer form untouched', async t => {
  const page = browser(t)
  const { child, events } = nestedRecord(t, page)
  const outer = nestedRecord(t, page).child
  assert.notEqual(outer.draftGroup, child.draftGroup)
  outer.set('title', 'Unsaved parent')
  const send = t.mock.method(globalThis, 'fetch', async () => Response.json({ saved: true }))
  const gallery = reorderedGallery(t, page, child.draftGroup)
  child.set('title', 'After')
  await child.submit('save')
  assert.equal(send.mock.callCount(), 0)
  assert.deepEqual(events, [])
  assert.ok(child.getState().message)
  assert.equal(child.getState().busy, false)
  assert.equal(gallery.getState().dirty, true)
  gallery.discard()
  await child.submit('save')
  assert.equal(send.mock.callCount(), 1)
  assert.deepEqual(events, ['saved'])
  assert.deepEqual(page.visits, [])
  assert.equal(page.canUnload(), false)
  assert.equal(outer.getState().values.title, 'Unsaved parent')
  outer.set('title', 'Before')
  assert.equal(page.canUnload(), true)
})

for (const leave of [false, true]) {
  test('a confirmed gallery write advances the nested revision for ' + (leave ? 'Save and leave' : 'Save'), async t => {
    const page = browser(t)
    const { child, events } = nestedRecord(t, page)
    const gallery = reorderedGallery(t, page, child.draftGroup)
    child.set('title', 'After')
    await gallery.save()
    const send = t.mock.method(globalThis, 'fetch', async (_url: string, _init: RequestInit) => Response.json({ saved: true }))
    if (leave) {
      child.dismiss()
      await setImmediate()
      page.choose('Save and leave')
      await setImmediate()
    } else await child.submit('save')
    assert.equal(send.mock.callCount(), 1)
    assert.deepEqual(JSON.parse(String(send.mock.calls[0].arguments[1].body)), { revision: '2', values: { title: 'After' } })
    assert.deepEqual(events, ['saved'])
  })
}

test('a gallery loaded at a different revision cannot rebase stale record edits', async t => {
  const page = browser(t)
  const { child, events } = nestedRecord(t, page, '0')
  const gallery = reorderedGallery(t, page, child.draftGroup)
  child.set('title', 'After')
  await gallery.save()
  const send = t.mock.method(globalThis, 'fetch', async (_url: string, _init: RequestInit) =>
    Response.json({ code: 'record_changed', record: { id: '4', revision: '2', values: { title: 'External edit' } } }, { status: 409 }))
  await child.submit('save')
  assert.equal(JSON.parse(String(send.mock.calls[0].arguments[1].body)).revision, '0')
  assert.equal(child.getState().conflict?.record.revision, '2')
  assert.deepEqual(events, [])
})

test('closing a clean nested record can save just its gallery while the outer guard stays active', async t => {
  const page = browser(t)
  const { child, events } = nestedRecord(t, page)
  const parent = page.register({ beforeLeave: () => false })
  const gallery = reorderedGallery(t, page, child.draftGroup)
  const send = t.mock.method(globalThis, 'fetch', async () => Response.json({ saved: true }))
  child.dismiss()
  await setImmediate()
  assert.deepEqual(events, [])
  page.choose('Stay')
  await setImmediate()
  assert.equal(gallery.getState().dirty, true)
  child.dismiss()
  await setImmediate()
  page.choose('Save and leave')
  await setImmediate()
  assert.equal(gallery.getState().revision, '2')
  assert.equal(gallery.getState().dirty, false)
  assert.equal(send.mock.callCount(), 0)
  assert.deepEqual(events, ['dismissed'])
  assert.deepEqual(page.visits, [])
  assert.equal(page.canUnload(), false)
  parent()
  assert.equal(page.canUnload(), true)
})

test('a nested record and gallery share a single discard decision without individual saves', async t => {
  const page = browser(t)
  const { child, events } = nestedRecord(t, page)
  child.set('title', 'After')
  const gallery = reorderedGallery(t, page, child.draftGroup)
  child.dismiss()
  await setImmediate()
  assert.deepEqual(page.buttons().map(node => node.textContent), ['Cancel', 'Discard changes'])
  page.choose('Cancel')
  await setImmediate()
  assert.deepEqual(events, [])
  assert.equal(child.getState().values.title, 'After')
  assert.equal(gallery.getState().dirty, true)
  child.dismiss()
  await setImmediate()
  page.choose('Discard changes')
  await setImmediate()
  assert.deepEqual(events, ['dismissed'])
  assert.equal(page.document.body.children.some(node => node.open), false)
})

test('a local group rejects stale, cleaned, newly dirty and unmounted drafts while deciding', async t => {
  const page = browser(t)
  const { child, events, release } = nestedRecord(t, page)
  const draftGroup = child.draftGroup
  let version = 1
  let saves = 0
  const field = page.register({ draftGroup, revision: () => version, save() { saves++; return true } })
  child.dismiss()
  await setImmediate()
  version++
  page.choose('Save and leave')
  await setImmediate()
  assert.equal(saves, 0)
  assert.deepEqual(events, [])
  child.dismiss()
  await setImmediate()
  field.sync(false)
  await setImmediate()
  assert.equal(page.document.body.children.some(node => node.open), false)
  field.sync(true)
  child.dismiss()
  await setImmediate()
  const another = page.register({ draftGroup })
  await setImmediate()
  assert.equal(page.document.body.children.some(node => node.open), false)
  another()
  child.dismiss()
  await setImmediate()
  release()
  await setImmediate()
  assert.equal(page.document.body.children.some(node => node.open), false)
  assert.deepEqual(events, [])
  assert.equal(saves, 0)
})

test('without a router only a clean nested record closes immediately', t => {
  const { child, events } = nestedRecord(t)
  child.set('title', 'Changed')
  child.dismiss()
  assert.deepEqual(events, [])
  child.set('title', 'Before')
  child.dismiss()
  assert.deepEqual(events, ['dismissed'])
})

test('local consent belongs to the original clean record and its current field registrations', async t => {
  const page = browser(t)
  const draftGroup = {}
  let version = 1
  const owner = page.register({ draftGroup, active: () => false, revision: () => version })
  const clean = owner.requestLeave()
  const field = page.register({ draftGroup })
  assert.equal(await clean, false)
  const changed = owner.requestLeave()
  await setImmediate()
  version++
  page.choose('Discard changes')
  assert.equal(await changed, false)
  const moved = owner.requestLeave()
  await setImmediate()
  field.sync(true, { draftGroup: {} })
  assert.equal(await moved, false)
  assert.equal(await owner.requestLeave(), true)
  field.sync(true)
  const same = owner.requestLeave()
  await setImmediate()
  page.register({ draftGroup: {} })
  page.choose('Discard changes')
  assert.equal(await same, true)
})

test('the accepted list visit may replace an empty last page from onSuccess before onFinish', async t => {
  const page = browser(t)
  const resource = { key: 'posts', title: 'Posts', url: '/admin/posts', fields: [], canCreate: true }
  const backUrl = '/admin/posts?filter.active=1&page=2'
  const refresh = '/admin/posts?filter.active=1'
  const send = t.mock.method(globalThis, 'fetch', async () => Response.json({ location: backUrl }))
  const editor = createEditor({
    resource, mode: 'edit', backUrl, submitUrl: '/admin/posts/2', nativeForms: true,
    record: { id: '2', revision: '1', values: { title: 'Before' } },
  }, () => assert.fail('unexpected redirect'), page.router)
  t.after(editor.subscribe(() => {}))
  editor.set('title', 'After')
  page.holdVisit()
  editor.dismiss()
  await setImmediate()
  page.choose('Save and leave')
  await setImmediate()
  assert.equal(send.mock.callCount(), 1)
  assert.deepEqual(page.targets, [[backUrl, false]])
  assert.equal(page.visit(backUrl), false)
  page.succeedVisit({ component: 'Flint/Resources/Index', props: { resource, gridPager: { refresh } } })
  assert.deepEqual(page.targets, [[backUrl, false], [refresh, true]])
  assert.equal(send.mock.callCount(), 1)
})
