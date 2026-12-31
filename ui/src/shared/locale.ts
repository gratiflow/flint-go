import { panelURL } from './panelPath.ts'

import type { ErrorProps, FailureDetails, Localized, ShellProps } from './contracts.ts'
import { notifyServer, readNotification } from './feedback.ts'
import { rejectionNotice, requestJSON } from './request.ts'

interface LocalePage {
  props: Record<string, unknown>
  onceProps?: Record<string, { prop?: string | number }>
}

// The standalone component SDK also ships this module without Inertia.
type LocaleListener<T> = (event: { detail: T }) => void
interface LocaleVisit {
  id: string
  only?: string[]
  except?: string[]
  reset?: string[]
}

export interface LocaleRouter {
  on?: {
    (event: 'start' | 'finish', listener: LocaleListener<{ visit: LocaleVisit }>): void
    (event: 'beforeUpdate', listener: LocaleListener<{ page: LocalePage }>): void
    (event: 'navigate' | 'success' | 'error', listener: LocaleListener<{ page?: LocalePage, visitId?: string }>): void
  }
  reload(options?: {
    only?: string[]
    preserveErrors?: boolean
    showProgress?: boolean
    onStart?: () => void
    onBeforeUpdate?: (page: LocalePage) => void
    onHttpException?: () => boolean
    onNetworkError?: () => boolean
    onFinish?: (visit: { cancelled?: boolean; interrupted?: boolean }) => void
  }): void
}

export type Language = string
export type Parameters = Record<string, string | number>

export interface LocaleSpec {
  code: string
  label: string
  shortLabel?: string
  dir?: 'ltr' | 'rtl'
}

export const defaultLocales: readonly LocaleSpec[] = [
  { code: 'en', label: 'English', shortLabel: 'EN' },
  { code: 'ru', label: 'Русский', shortLabel: 'RU' },
]

const localeTagPattern = /^[A-Za-z]{2,8}(?:-[A-Za-z0-9]{1,8}){0,3}$/

export function normalizeLocaleTag(value: unknown): string | undefined {
  if (typeof value !== 'string') return undefined
  const trimmed = value.trim()
  if (!trimmed || trimmed.length > 32 || !localeTagPattern.test(trimmed)) return undefined
  return trimmed
}

function localeKey(language: Language): string {
  return language.trim().toLowerCase()
}

function baseLocale(key: string): string {
  const dash = key.indexOf('-')
  return dash > 0 ? key.slice(0, dash) : key
}

// Built-in non-English catalogs load on demand so cold English visits never download them.
const builtInCatalogs = new Map<string, Record<string, string>>()
const builtInLoaders: Record<string, () => Promise<Record<string, string>>> = {
  ru: () => import('./locales/ru.ts').then(module => module.russianMessages),
}
const pendingLoads = new Map<string, Promise<void>>()

export function ensureLocale(language: Language): Promise<void> {
  const base = baseLocale(localeKey(language))
  if (builtInCatalogs.has(base) || !Object.hasOwn(builtInLoaders, base)) return Promise.resolve()
  const existing = pendingLoads.get(base)
  if (existing) return existing
  const promise = builtInLoaders[base]!().then(messages => {
    builtInCatalogs.set(base, messages)
    pendingLoads.delete(base)
    // A pre-admission error can render in another language on the same client.
    publish({})
  }, error => {
    pendingLoads.delete(base)
    throw error
  })
  pendingLoads.set(base, promise)
  return promise
}

// Registered application text is separate from built-in panel copy. An
// unrelated Flint message must never rename a host destination or widget.
const catalogs = new Map<string, Record<string, string>>()
const overrides = new Map<string, Record<string, string>>()
let serverMessages: ShellProps['localeMessages']

export function registerMessages(locale: Language, messages: Record<string, string>) {
  const tag = normalizeLocaleTag(locale)
  if (!tag) throw new Error(`Invalid locale code: ${String(locale)}`)
  const key = tag.toLowerCase()
  catalogs.set(key, { ...catalogs.get(key), ...messages })
  if (localeRouter) {
    // Explicit SDK registrations after boot win over that panel's snapshots.
    overrides.set(key, { ...overrides.get(key), ...messages })
    const active = localeKey(state.language)
    if (key === active || key === baseLocale(active)) publish({})
  }
}

function entry(catalog: Record<string, string> | undefined, message: string) {
  return catalog && Object.hasOwn(catalog, message) ? catalog[message] : undefined
}

function lookupHostMessage(key: string, message: string, pageMessages?: ShellProps['localeMessages']) {
  // The server already resolved base + exact for this language alone.
  const active = pageMessages ?? (key === localeKey(state.language) ? serverMessages : undefined)
  return entry(overrides.get(key), message) ?? entry(active, message)
    ?? entry(catalogs.get(key), message) ?? entry(catalogs.get(baseLocale(key)), message)
}

function lookupBuiltInMessage(key: string, message: string): string | undefined {
  return entry(builtInCatalogs.get(baseLocale(key)), message)
}

function lookupCatalog(key: string, message: string) {
  return lookupHostMessage(key, message) ?? lookupBuiltInMessage(key, message)
}

const errors: Record<string, string> = {
  workspace_save_failed: 'Could not save settings.',
  workspace_changed: 'These settings changed elsewhere. Reload to review them.',
  workspace_too_large: 'These settings exceed the size limit.',
  invalid_workspace: 'Invalid workspace settings.',
  invalid_filters: 'Invalid filters. Check the URL or reset the filters.',
  invalid_request: 'Invalid panel request.',
  invalid_import: 'Invalid import file or column mapping.',
  import_stale: 'The import preview is out of date. Preview the file again.',
  import_limit: 'The import exceeds the configured limits.',
  import_max_length: 'Use at most {limit} characters.',
  invalid_value: 'Provide a valid value.',
  unavailable_relation: 'No available record matches this value.',
  duplicate_key: 'The file repeats this match key.',
  duplicate_value: 'The file repeats this unique value.',
  ambiguous_match: 'More than one record matches this key.',
  trashed_match: 'A matching record is in the trash.',
  unique_conflict: 'This value is already in use.',
  operation_denied: 'This operation is unavailable.',
  request_too_large: 'The panel request is too large.',
  delete_values: 'A delete request cannot contain field values.',
  check_fields: 'Check the submitted fields.',
  record_changed: 'This record changed since you opened it.',
  field_too_long: 'The character limit has been exceeded.',
  field_required: 'This field is required.',
  field_value_required: 'Enter a value for this field.',
  invalid_text: 'Enter a valid text value.',
  invalid_html: 'Enter HTML as text.',
  invalid_richtext: 'Enter valid formatted text (up to 32 KB).',
  invalid_textarea: 'Enter a valid text value.',
  invalid_boolean: 'Choose a valid boolean value.',
  price_changed: 'The price changed. Review the new amount and save again.',
  invalid_slug: 'Use lowercase letters, numbers and single hyphens.',
  invalid_choice: 'Select an available option.',
  invalid_integer: 'Enter a valid integer.',
  field_readonly: 'This field cannot be changed.',
  unknown_field: 'This field is unknown.',
  invalid_revision: 'The revision is invalid.',
  invalid_snapshot: 'Reopen the record before saving.',
  invalid_section_values: 'Provide the values for this section.',
  invalid_palette: 'Choose a supported palette.',
  invalid_fill: 'Choose a supported button fill.',
  invalid_background_fill: 'Choose a supported background fill.',
  invalid_background_intensity: 'Choose an intensity from 0 to 100.',
  invalid_color: 'Enter a color in #RRGGBB format.',
  invalid_mode: 'Choose system, light, or dark.',
  appearance_changed: 'The project appearance changed since you opened it.',
  appearance_forbidden: 'You cannot change the project appearance.',
  appearance_signin: 'Sign in to save your appearance.',
  session_expired: 'Your session expired. Sign in again before retrying.',
  operation_failed: 'The operation could not be completed.',
  unconfirmed_mutation: 'The result could not be confirmed. Check the record before retrying.',
  unauthenticated: 'Sign in to continue.',
  sso_unavailable: 'SSO verification is temporarily unavailable. Your changes were not saved. Try again.',
}

function interpolate(message: string, parameters?: Parameters) {
  return parameters ? message.replace(/\{(\w+)\}/g, (_, name) => String(parameters[name] ?? `{${name}}`)) : message
}

export function translate(language: Language, message: string, parameters?: Parameters) {
  const found = lookupCatalog(localeKey(language), message)
  return interpolate(found ?? message, parameters)
}

// A pre-admission 403 keeps the legacy revision "0" but has no locale module.
// Its strings and the unversioned SSO error copy belong only to that screen.
function errorProjection(props: ErrorProps) {
  return props.localeRevision === undefined || (!props.localeUrl && (props.error?.status ?? props.status) === 403)
}

export function errorPageText(props: ErrorProps, language: Language, message: string) {
  if (!errorProjection(props)) return translate(language, message)
  const key = localeKey(props.locale ?? language)
  return lookupHostMessage(key, message, props.localeMessages ?? {}) ?? lookupBuiltInMessage(key, message) ?? message
}

export function localized(language: Language, fallback: string, choices?: Localized) {
  if (!choices) return fallback
  const exact = choices[language]
  if (exact) return exact
  const base = baseLocale(language)
  return choices[base.toLowerCase()] || choices[base] || fallback
}

export function hostLabel(language: Language, label: string, labels?: Localized) {
  return localized(language, lookupHostMessage(localeKey(language), label) ?? label, labels)
}

export function localizedTitle(language: Language, { title, sourceTitle, titles }: { title: string, sourceTitle?: string, titles?: Localized }) {
  return hostLabel(language, sourceTitle ?? title, titles)
}

export function localizedError(language: Language, fallback = '', code?: string, parameters?: Parameters) {
  const english = code && Object.hasOwn(errors, code) ? errors[code] : undefined
  if (!english) return fallback
  const key = localeKey(language)
  const translated = lookupHostMessage(key, `error.${code}`) ?? lookupHostMessage(key, english)
    ?? lookupBuiltInMessage(key, `error.${code}`) ?? lookupBuiltInMessage(key, english)
  if (translated !== undefined) return interpolate(translated, parameters)
  return interpolate(fallback || english, parameters)
}

function pluralCategory(language: Language, count: number): Intl.LDMLPluralRule {
  try {
    return new Intl.PluralRules(language).select(count)
  } catch {
    return count === 1 ? 'one' : 'other'
  }
}

export function recordCount(language: Language, count: number) {
  const key = localeKey(language)
  const form = pluralCategory(language, count)
  const custom = lookupCatalog(key, `recordCount.${form}`) ?? lookupCatalog(key, 'recordCount.other')
  if (custom) return interpolate(custom, { count })
  if (key === 'ru' || key.startsWith('ru-')) {
    return `${count} ${form === 'one' ? 'запись' : form === 'few' ? 'записи' : 'записей'}`
  }
  return `${count} ${count === 1 ? 'record' : 'records'}`
}

export interface LocaleState {
  language: Language
  revision: string
  saving: boolean
  error: string
  locales: readonly LocaleSpec[]
}

let state: LocaleState = { language: 'en', revision: '0', saving: false, error: '', locales: defaultLocales }
let feedbackMessages: ShellProps['feedbackMessages']
let versioned = false
let localeRouter: LocaleRouter | undefined
const localeReloads = new WeakSet<LocalePage>()
const subscribers = new Set<() => void>()

function validLocales(value: unknown): readonly LocaleSpec[] | undefined {
  if (!Array.isArray(value) || value.length === 0) return undefined
  const items: LocaleSpec[] = []
  for (const raw of value) {
    if (!raw || typeof raw !== 'object') continue
    const entry = raw as Partial<LocaleSpec>
    const code = normalizeLocaleTag(entry.code)
    const label = typeof entry.label === 'string' ? entry.label.trim() : ''
    if (!code || !label) continue
    items.push({
      code,
      label,
      ...(typeof entry.shortLabel === 'string' && entry.shortLabel.trim() ? { shortLabel: entry.shortLabel.trim() } : {}),
      ...(entry.dir === 'ltr' || entry.dir === 'rtl' ? { dir: entry.dir } : {}),
    })
  }
  return items.length > 0 ? items : undefined
}

function publish(patch: Partial<LocaleState>) {
  state = { ...state, ...patch }
  if (typeof document !== 'undefined' && document.documentElement) {
    document.documentElement.lang = state.language
    const hasDir = state.locales.some(item => item.dir === 'rtl' || item.dir === 'ltr')
    if (hasDir) {
      const current = state.locales.find(item => localeKey(item.code) === localeKey(state.language))
      document.documentElement.dir = current?.dir ?? 'ltr'
    }
  }
  for (const subscriber of subscribers) subscriber()
}

function localePreference(language: unknown, revision: unknown): Pick<LocaleState, 'language' | 'revision'> | undefined {
  const normalized = normalizeLocaleTag(language)
  if (!normalized) return
  if (typeof revision !== 'string' || !/^\d+$/.test(revision)) return
  return { language: normalized, revision }
}

function hasCatalog(messages: unknown): messages is Record<string, unknown> {
  return Boolean(messages && typeof messages === 'object' && !Array.isArray(messages))
}

function receive(props: ShellProps, once?: LocalePage['onceProps'], initial = false) {
  const { locales, feedbackMessages: messages, localeMessages } = props
  const preference = initial && !once
    ? localePreference(props.locale ?? 'en', props.localeRevision ?? '0')
    : localePreference(props.locale, props.localeRevision)
  if (!preference) return
  const { language, revision } = preference
  // A merged partial response can keep both old Once keys and the old
  // preference, while replacing just one dictionary. Never reopen a revision.
  if (!initial && versioned && BigInt(revision) <= BigInt(state.revision)) return

  // Inertia merges partial props before callbacks and can reuse equal objects.
  // Only the Once keys identify the snapshot to which both values belong.
  const suffix = `.${language}.${revision}`
  const withMessages = localeMessages !== undefined || (!initial && serverMessages !== undefined)
    || once?.['flint.localeMessages' + suffix] !== undefined
  if (once) {
    const matches = (prop: string) => once['flint.' + prop + suffix]?.prop === prop
    if (!matches('feedbackMessages') || (withMessages && !matches('localeMessages'))) return
  }
  if ((once || (!initial && (feedbackMessages || language !== state.language))) && !hasCatalog(messages)) return
  if (!initial && !once && language !== state.language && (messages === feedbackMessages ||
    (withMessages && localeMessages === serverMessages))) return
  if (withMessages && (!hasCatalog(localeMessages) ||
    (localeMessages !== serverMessages && Object.values(localeMessages).some(value => typeof value !== 'string')))) return

  const parsedLocales = validLocales(locales)
  versioned = props.localeRevision !== undefined
  feedbackMessages = messages
  serverMessages = localeMessages
  void ensureLocale(language).catch(() => {})
  publish({ language, revision, error: '', locales: parsedLocales ?? (initial ? defaultLocales : state.locales) })
  return true
}

function catalogFields() {
  const fields = ['locale', 'localeRevision', 'feedbackMessages']
  if (serverMessages !== undefined) fields.push('localeMessages')
  return fields
}

function watchLocaleVisits(router: LocaleRouter) {
  if (!router.on) return
  // Inertia merges Once metadata as well as props, so two separate partial
  // requests can leave a complete-looking set of keys on the page.
  const visits = new Map<string, 'unrelated' | 'partial' | 'complete'>()
  const pending = new WeakMap<LocalePage, NonNullable<LocalePage['onceProps']>>()
  router.on('start', ({ detail: { visit } }) => {
    const { only = [], except = [], reset = [] } = visit
    const requested = [...only, ...reset]
    const fields = catalogFields()
    const selected = fields.filter(field => (!requested.length || requested.includes(field)) && !except.includes(field))
    // Dotted filters deep-merge old translations, even if a parent is also requested.
    if ([...requested, ...except].some(path => path.startsWith('localeMessages.') || path.startsWith('feedbackMessages.'))) {
      visits.set(visit.id, 'partial')
    } else {
      visits.set(visit.id, !selected.length ? 'unrelated' : selected.length === fields.length ? 'complete' : 'partial')
    }
  })
  router.on('finish', ({ detail: { visit } }) => { visits.delete(visit.id) })
  router.on('beforeUpdate', ({ detail: { page } }) => {
    const once = page.onceProps
    if (!once) return
    // Inertia would advertise every retained key on the next visit, although
    // each prop holds just one dictionary. Drop ambiguous cache entries before
    // the page is saved to history. A newer pair keeps its matching keys.
    const next = localePreference(page.props.locale, page.props.localeRevision)
    const advancing = next && (!versioned || BigInt(next.revision) > BigInt(state.revision))
    for (const prop of ['feedbackMessages', 'localeMessages']) {
      const prefix = 'flint.' + prop + '.'
      const keys = Object.keys(once).filter(key => key.startsWith(prefix))
      const keep = next && (advancing || keys.length === 1) && prefix + next.language + '.' + next.revision
      for (const key of keys) {
        if (key !== keep) delete once[key]
      }
    }
    // beforeUpdate has no visit ID. Keep partial snapshots out of history
    // and Once. Only a concurrent complete visit may use these keys by ID.
    if ([...visits.values()].includes('partial') && !localeReloads.has(page)) {
      pending.set(page, { ...once })
      for (const key of Object.keys(once)) {
        if (key.startsWith('flint.feedbackMessages.') || key.startsWith('flint.localeMessages.')) delete once[key]
      }
    }
  })
  function receivePage({ detail: { page, visitId } }: { detail: { page?: LocalePage, visitId?: string } }) {
    if (!page) return
    const props: ErrorProps & Record<string, unknown> = page.props
    if (errorProjection(props)) {
      const language = normalizeLocaleTag(props.locale)
      if (language) void ensureLocale(language).catch(() => {})
      return
    }
    // Our own reload must wait for onFinish, including preserved validation errors.
    const visit = visitId && visits.get(visitId)
    const withheld = pending.get(page)
    pending.delete(page)
    if (localeReloads.has(page) || (visit && visit !== 'complete')) return
    receive(props, (visit === 'complete' && withheld) || page.onceProps || {})
  }
  router.on('navigate', receivePage)
  // A replacement may complete with or without preserved form errors.
  router.on('success', receivePage)
  router.on('error', receivePage)
}

function reloadCatalog(saved: Pick<LocaleState, 'language' | 'revision'>, isActive: () => boolean) {
  return new Promise<void>(resolve => {
    let started = false
    let fresh: LocalePage | undefined
    const only = catalogFields()
    // Account form labels and validation messages are localized on the server.
    if (globalThis.location?.pathname === panelURL('/auth/account') ||
      globalThis.location?.pathname === panelURL('/settings/two-factor')) only.push('accountSecurity')
    localeRouter?.reload({
      only,
      preserveErrors: true,
      showProgress: true,
      onStart: () => { started = true },
      onBeforeUpdate: page => {
        localeReloads.add(page)
        const next = localePreference(page.props.locale, page.props.localeRevision)
        if (isActive() && next && (BigInt(next.revision) > BigInt(saved.revision) ||
          (next.revision === saved.revision && next.language === saved.language))) fresh = page
      },
      onHttpException: () => false,
      onNetworkError: () => false,
      onFinish: visit => {
        // onSuccess is skipped if the preserved editor errors are still present.
        if (fresh && isActive() && !visit.cancelled && !visit.interrupted) {
          receive(fresh.props, fresh.onceProps ?? {})
        }
        resolve()
      },
    })
    // A host before hook can prevent the reload without calling onFinish.
    if (!started) resolve()
  })
}

export function feedbackMessage(key: string) {
  return readNotification(feedbackMessages?.[key])
}

export const currentLocale = {
  initialize(router: LocaleRouter, props: ErrorProps, once?: LocalePage['onceProps']) {
    localeRouter = router
    overrides.clear()
    const projection = errorProjection(props)
    if (projection || !receive(props, once, true)) {
      receive({
        locale: normalizeLocaleTag(props.locale) ?? 'en',
        feedbackMessages: projection ? props.feedbackMessages : undefined,
      }, undefined, true)
    }
    watchLocaleVisits(router)
  },
  getState: () => state,
  subscribe(subscriber: () => void) {
    subscribers.add(subscriber)
    return () => { subscribers.delete(subscriber) }
  },
  receive(props: ShellProps) {
    receive(props)
  },
  async save(url: string, locale: Language) {
    if (state.saving || state.language === locale) return
    const source = typeof window === 'undefined' ? undefined : window.location.href
    const isActive = () => source === undefined || window.location.href === source
    publish({ saving: true, error: '' })
    const reportFailure = (value?: unknown, details?: FailureDetails) => {
      const notice = readNotification(value) ?? feedbackMessage('Could not confirm the language change.')
      publish({ error: notice?.message ?? 'Could not save the language.' })
      notifyServer(notice, details)
    }
    try {
      const [{ response, data }] = await Promise.all([
        requestJSON<Pick<ShellProps, 'locale' | 'localeRevision'> & { syncWarning?: unknown }>(
          url, 'POST', { locale }, { 'X-Flint-Feedback-Catalog': 'inertia' },
        ),
        ensureLocale(locale).catch(() => {}),
      ])
      const saved = localePreference(data.locale, data.localeRevision)
      if (!response.ok || !saved) {
        reportFailure(response.ok || response.status >= 500 ? undefined : readNotification(data.notification) ?? rejectionNotice(response.status), data)
        return
      }
      if (BigInt(state.revision) < BigInt(saved.revision) && isActive()) {
        await reloadCatalog(saved, isActive).catch(() => {})
      }
      const synchronized = state.revision === saved.revision && state.language === saved.language && hasCatalog(feedbackMessages)
      if (synchronized || BigInt(state.revision) > BigInt(saved.revision)) return
      const warning = readNotification(data.syncWarning)
      publish({ error: warning?.message ?? 'Could not update the panel language.' })
      notifyServer(warning)
    } catch {
      reportFailure()
    } finally {
      publish({ saving: false })
    }
  },
}
