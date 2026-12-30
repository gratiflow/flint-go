import type { Router, VisitOptions } from '@inertiajs/core'

import '../native/session-history.js'
import { confirmDraftAction, hasConfirmationOverride } from './feedback.ts'
import { currentLocale, translate } from './locale.ts'
import { trackHistoryCorrection } from './renderedPage.ts'

type Decision = boolean | Promise<boolean>

export interface DraftLeaveContext {
  kind: 'visit' | 'history' | 'exit' | 'local'
  url?: URL
  method?: string
}

export interface DraftGuardOptions {
  /** The built-in dialog offers this action for a single draft. Only true continues. */
  save?: () => Decision
  /** Navigation only. Every affected guard must supply the same aggregate handler. */
  saveAll?: () => Decision
  /** Make the entire decision for this editor instead of showing the built-in dialog. */
  beforeLeave?: (context: DraftLeaveContext) => Decision
  /** Same-document destinations where the editor and its draft survive. */
  keep?: (url: URL, method: string) => boolean
  /** Return a stable value identifying the current revision of this draft. */
  revision?: () => unknown
  title?: string
  message?: string
}

export interface DraftGuard {
  /** Ask about this editor alone before closing it or switching records locally. */
  requestLeave(): Promise<boolean>
}

export interface DraftScope extends DraftGuardOptions {
  /** Field drafts that are closed together with their owning record. */
  draftGroup?: object
  active?: () => boolean
  onFormBlocked?: () => void
}

export type DraftGuardRegistration = DraftGuard & (() => void) & {
  sync(active?: boolean, options?: DraftScope): void
  canSubmitForm(local?: boolean): boolean
  startForm(id: string, dispatch: () => boolean): boolean
  requestUnload(url: URL, resume: () => void): Promise<boolean>
}

type EditorRouter = Pick<Router, 'on' | 'visit'>
interface Editor {
  options: DraftScope
  generation: number
  mounted: boolean
}

interface Attempt {
  editors: Editor[]
  local?: Editor
  controller: AbortController
  canClean?: Set<Editor>
  source?: string
  visiting?: boolean
  restoring?: Promise<void>
  current?: (expected?: string) => boolean
}

interface HistoryRequest {
  source?: string
  destination?: string
  url?: string
  defer(
    decide: () => Promise<boolean>,
    finish: (accepted: boolean) => void,
    restoring?: (promise: Promise<void>) => void,
    current?: (expected?: string) => boolean,
  ): void
}

function prompt(options: DraftGuardOptions, save: 'save' | 'saveAll' | undefined, trigger?: HTMLElement, signal?: AbortSignal) {
  const { language } = currentLocale.getState()
  const t = (message: string) => translate(language, message)
  const offer = save && !hasConfirmationOverride()
  return confirmDraftAction({
    title: options.title ?? t(offer ? 'Save changes before leaving?' : 'Discard unsaved changes?'),
    message: options.message,
    confirmLabel: t(offer ? 'Leave without saving' : 'Discard changes'),
    cancelLabel: t(offer ? 'Stay' : 'Cancel'),
    danger: true,
    trigger,
  }, offer ? t(save === 'saveAll' ? 'Save all and leave' : 'Save and leave') : undefined, signal)
}

// A parent and its nested editor share the navigation listeners and one
// pending destination. Local dismissal only includes the record and its fields.
const guards = new WeakMap<EditorRouter, ReturnType<typeof createGuard>>()

export function guardEditor(router: EditorRouter, scope: DraftScope = {}): DraftGuardRegistration {
  let guard = guards.get(router)
  if (!guard) {
    guard = createGuard(router)
    guards.set(router, guard)
  }
  return guard.register(scope)
}

function createGuard(router: EditorRouter) {
  const active = new Set<Editor>()
  let pending: Attempt | undefined
  let formOwner: { editor: Editor, id: string } | undefined
  let remove: (() => void) | undefined
  let approvedUnload = false

  function syncListeners() {
    if (active.size || pending) remove ??= install()
    else {
      remove?.()
      remove = undefined
      approvedUnload = false
    }
  }

  function belongsTo(owner: Editor, editor: Editor) {
    const group = owner.options.draftGroup
    return owner === editor || (group !== undefined && group === editor.options.draftGroup)
  }

  function localEditors(owner: Editor) {
    return [...active].filter(editor => belongsTo(owner, editor))
  }

  function register(scope: DraftScope): DraftGuardRegistration {
    const editor = { options: scope, mounted: true, generation: 0 }
    function sync(enabled = scope.active?.() ?? true, options: DraftScope = scope) {
      if (!editor.mounted) return
      const moved = editor.options.draftGroup !== options.draftGroup
      editor.options = options
      if (pending?.local) {
        const included = pending.editors.includes(editor)
        // A prompt cannot authorize a field that joined the form afterwards.
        if ((moved && (included || pending.local === editor)) ||
            (enabled && !included && belongsTo(pending.local, editor))) cancel()
      }
      if (enabled === active.has(editor)) return
      if (enabled) {
        editor.generation++
        active.add(editor)
      } else {
        active.delete(editor)
        // A regular Save can finish while a navigation prompt is opening.
        // The prompt no longer represents that draft and must not write it again.
        if (pending?.editors.includes(editor) && !pending.canClean?.has(editor) && !pending.visiting) cancel()
      }
      syncListeners()
    }
    function release() {
      editor.mounted = false
      active.delete(editor)
      if (pending && !pending.visiting && (pending.local === editor || pending.editors.includes(editor))) cancel()
      syncListeners()
    }
    function requestLeave() {
      if (!editor.mounted || pending) return Promise.resolve(false)
      const attempt = begin(localEditors(editor))
      attempt.local = editor
      if (!attempt.editors.length) {
        return Promise.resolve().then(() => {
          const clean = pending === attempt
          finish(attempt)
          return clean
        })
      }
      return run(attempt, { kind: 'local' })
    }
    function requestUnload(url: URL, resume: () => void) {
      if (!editor.mounted || pending) return Promise.resolve(false)
      return exit(url, 'get', resume)
    }
    function startForm(id: string, dispatch: () => boolean) {
      if (!editor.mounted || formOwner) return false
      formOwner = { editor, id }
      try {
        return dispatch()
      } finally {
        formOwner = undefined
      }
    }
    sync()
    return Object.assign(release, {
      sync, requestLeave, requestUnload, startForm,
      // The server chooses the JSON redirect after writing, so there is no
      // destination yet against which to evaluate a sibling's keep policy.
      canSubmitForm: (local = false) => editor.mounted && !pending && allowsForm(editor, local ? localEditors(editor) : active),
    })
  }

  function allowsForm(owner: Editor, editors: Iterable<Editor>) {
    for (const editor of editors) {
      if (editor === owner) continue
      owner.options.onFormBlocked?.()
      return false
    }
    return true
  }

  function begin(editors: Editor[]): Attempt {
    pending = { editors, controller: new AbortController() }
    return pending
  }

  function finish(attempt: Attempt) {
    if (pending !== attempt) return
    pending = undefined
    syncListeners()
  }

  function cancel() {
    const attempt = pending
    if (!attempt) return
    attempt.controller.abort()
    finish(attempt)
  }

  function affected(context: DraftLeaveContext) {
    return [...active].filter(({ options }) => {
      if (!context.url || context.kind === 'exit') return true
      try {
        return options.keep?.(new URL(context.url), context.method!) !== true
      } catch {
        return true
      }
    })
  }

  async function decide(attempt: Attempt, context: DraftLeaveContext, trigger?: HTMLElement) {
    const { editors, controller } = attempt
    const source = window.location.href
    attempt.source = source
    const cleanOwner = attempt.local && !editors.includes(attempt.local) ? attempt.local : undefined
    const ownerRevision = cleanOwner?.options.revision?.()
    const snapshot = editors.map(editor => ({
      editor, generation: editor.generation, revision: editor.options.revision?.(), custom: !!editor.options.beforeLeave, clean: false,
    }))
    const approvedClean = new Set<Editor>()
    attempt.canClean = approvedClean
    function current(expected = source) {
      if (attempt !== pending || expected !== window.location.href || (trigger && !trigger.isConnected)) return false
      if (cleanOwner && !Object.is(ownerRevision, cleanOwner.options.revision?.())) return false
      if (context.kind !== 'local' && affected(context).some(editor => !editors.includes(editor))) return false
      return snapshot.every(item => {
        const { editor, generation, custom } = item
        if (!editor.mounted || editor.generation !== generation) return false
        const revision = editor.options.revision?.()
        if (active.has(editor)) return custom === !!editor.options.beforeLeave && Object.is(revision, item.revision)
        if (!approvedClean.has(editor)) return false
        // A successful save may replace the dirty revision with a clean one.
        // Subsequent replacements still invalidate the approved traversal.
        if (!item.clean) {
          item.clean = true
          item.revision = revision
        }
        return Object.is(revision, item.revision)
      })
    }
    attempt.current = current

    const ordinary = editors.filter(editor => !editor.options.beforeLeave)
    for (const editor of editors) {
      if (ordinary.includes(editor)) continue
      const input = { ...context, url: context.url && new URL(context.url) }
      approvedClean.add(editor)
      if (await editor.options.beforeLeave?.(input) !== true) return false
      if (attempt.restoring) await attempt.restoring
      if (!current()) return false
    }
    if (!ordinary.length) return true
    const first = ordinary[0]
    function saveMode() {
      if (ordinary.length !== editors.length || editors.some(editor => editor.options.beforeLeave)) return
      if (editors.length === 1 && first.options.save) return 'save'
      const all = first.options.saveAll
      if (context.kind !== 'local' && all && editors.every(editor => editor.options.saveAll === all)) return 'saveAll'
    }
    const mode = saveMode()
    const choice = await prompt(ordinary.length === 1 ? first.options : {}, mode, trigger, controller.signal)
    if (attempt.restoring) await attempt.restoring
    if (!choice || !current()) return false
    if (choice === 'save') {
      if (!mode || mode !== saveMode()) return false
      for (const editor of ordinary) approvedClean.add(editor)
      if (await first.options[mode]?.() !== true) return false
      if (attempt.restoring) await attempt.restoring
      return current()
    }
    return true
  }

  async function run(attempt: Attempt, context: DraftLeaveContext, resume?: () => void, trigger?: HTMLElement) {
    try {
      if (pending !== attempt) return false
      const aborted = new Promise<false>(resolve => attempt.controller.signal.addEventListener('abort', () => resolve(false), { once: true }))
      if (!await Promise.race([decide(attempt, context, trigger), aborted]) || !attempt.current?.()) return false
      resume?.()
      return true
    } catch {
      attempt.visiting = false
      return false
    } finally {
      // History owns the reservation through its final popstate. A started
      // visit owns it through onFinish or onCancel, even after a clean save.
      if (context.kind !== 'history' && !attempt.visiting) finish(attempt)
    }
  }

  function exit(url: URL, method: string, resume: () => void, trigger?: HTMLElement) {
    return run(begin([...active]), { kind: 'exit', url, method }, () => {
      approvedUnload = true
      try {
        resume()
      } finally {
        // A browser or another listener can still cancel a native navigation.
        window.setTimeout(() => { approvedUnload = false }, 0)
      }
    }, trigger)
  }

  function install() {
    const listeners = new AbortController()
    const { signal } = listeners
    type Replay = { url: string, method: string, event?: Event }
    let replay: Replay | undefined
    let submitting: { form: HTMLFormElement, event?: SubmitEvent } | undefined

    const off = router.on('before', event => {
      if (event.defaultPrevented) return
      const visit = event.detail.visit
      if (visit.prefetch) return
      if (replay && visit.url.href === replay.url && visit.method === replay.method) {
        replay.event = event
        replay = undefined
        return
      }
      // Partial refreshes and async reloads keep the editor mounted.
      if (visit.preserveState === true && visit.url.href === window.location.href &&
          (visit.only.length || (visit.async && visit.method === 'get'))) return
      const context: DraftLeaveContext = { kind: 'visit', url: visit.url, method: visit.method }
      if (pending) return false
      const editors = affected(context)
      if (visit.headers['X-Flint-Form'] === '1') {
        // A native write must start synchronously or return a veto to its
        // caller. Replaying a cancelled POST would detach its result.
        const owner = formOwner
        if (!owner || owner.id !== visit.headers['X-Flint-Form-Id']) return false
        if (!allowsForm(owner.editor, editors)) return false
        return
      }
      if (!editors.length) return
      const attempt = begin(editors)
      void run(attempt, context, () => {
        const resumed: Replay = { url: visit.url.href, method: visit.method }
        replay = resumed
        const callbacks: VisitOptions = visit
        try {
          router.visit(visit.url, {
            ...visit,
            onStart(actual) {
              attempt.visiting = true
              callbacks.onStart?.(actual)
            },
            onCancel() {
              finish(attempt)
              callbacks.onCancel?.()
            },
            onSuccess(page) {
              // The destination is committed. A list can now replace a
              // vanished final page from its success callback.
              finish(attempt)
              return callbacks.onSuccess?.(page)
            },
            onFinish(actual) {
              finish(attempt)
              callbacks.onFinish?.(actual)
            },
          })
          // A cached or instant visit can start later. A veto before dispatch
          // never gets a finish event, so it must release the reservation now.
          if (resumed.event && !resumed.event.defaultPrevented) attempt.visiting = true
        } finally {
          replay = undefined
        }
      })
      return false
    })

    function correcting(attempt: Attempt, restored: Promise<void>) {
      if (attempt.source) trackHistoryCorrection(attempt.source, restored)
    }

    window.addEventListener('flint:history-revalidate', event => {
      const detail = (event as CustomEvent<HistoryRequest>).detail
      if (pending) {
        // The first link (or local action) wins. Its callback may finish
        // while popstate still shows the wrong address.
        const attempt = pending
        attempt.restoring = new Promise(resolve => detail.defer(
          async () => false, () => resolve(), restored => correcting(attempt, restored),
        ))
        return
      }
      const context: DraftLeaveContext = { kind: 'history', method: 'get' }
      if (detail.destination) context.url = new URL(detail.destination)
      const editors = affected(context)
      if (!editors.length) return
      const attempt = begin(editors)
      attempt.source = detail.source
      if (detail.url) context.url = new URL(detail.url)
      detail.defer(() => run(attempt, context), accepted => {
        if (pending !== attempt) return
        approvedUnload = accepted && !detail.destination
        finish(attempt)
      }, promise => {
        attempt.restoring = promise
        correcting(attempt, promise)
      }, expected => attempt.current?.(expected) === true)
    }, { signal })

    window.addEventListener('pagehide', cancel, { signal })
    window.addEventListener('beforeunload', event => {
      if (approvedUnload || (!active.size && pending?.visiting)) {
        approvedUnload = false
        return
      }
      event.preventDefault()
      event.returnValue = true
    }, { signal })

    document.addEventListener('click', event => {
      if (event.defaultPrevented || event.button !== 0 || event.metaKey || event.ctrlKey || event.shiftKey || event.altKey) return
      const link = event.target instanceof Element && event.target.closest<HTMLAnchorElement>('a[data-flint-exit]')
      if (!link || (link.target && link.target !== '_self')) return
      event.preventDefault()
      if (pending) return
      const url = new URL(link.href)
      void exit(url, 'get', () => {
        if (link.href === url.href) window.location.assign(url.href)
        else approvedUnload = false
      }, link)
    }, { signal })
    document.addEventListener('submit', event => {
      const form = event.target
      if (!(form instanceof HTMLFormElement) || !form.hasAttribute('data-flint-exit')) return
      if (form === submitting?.form) {
        submitting.event = event
        return
      }
      if (event.defaultPrevented) return
      event.preventDefault()
      if (pending) return
      const url = new URL(form.action)
      const method = form.method
      void exit(url, method, () => {
        approvedUnload = false
        if (form.action !== url.href || form.method !== method) return
        submitting = { form }
        try {
          form.requestSubmit(event.submitter)
          approvedUnload = !!submitting.event && !submitting.event.defaultPrevented
        } finally {
          submitting = undefined
        }
      }, event.submitter ?? form)
    }, { signal })

    return () => {
      listeners.abort()
      off()
    }
  }

  return { register }
}
