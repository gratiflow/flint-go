import { confirmAction, notify } from './feedback.ts'
import { requestJSON } from './request.ts'

export type MonitorAction = {
  url: string
  confirmTitle?: string
  confirmMessage?: string
  confirmLabel?: string
  danger?: boolean
}

export type MonitorAttempt = {
  attempt: number
  failedAt?: string
  error?: string
}

export type MonitorCell = {
  text?: string
  key?: string
  url?: string
  time?: string
  localTime?: boolean
  tone?: string
  remove?: { url: string; confirmation: string }
  action?: MonitorAction
  note?: MonitorCell
  history?: MonitorAttempt[]
}

export type MonitorTable = {
  description: string
  columns: string[]
  rows: MonitorCell[][]
  empty?: string
}

export type MonitorScreen = MonitorTable & {
  title: MonitorCell
  snapshots?: MonitorTable
  links?: MonitorCell[]
  highlights?: MonitorCell[]
}

export function cellLabel(cell: MonitorCell, t: (key: string) => string) {
  return [cell.key && t(cell.key), cell.text].filter(Boolean).join(': ')
}

export function compactTime(time: string, language: string) {
  const instant = new Date(time)
  if (Number.isNaN(instant.getTime())) return time
  return new Intl.DateTimeFormat(language, {
    day: 'numeric', month: 'short', year: 'numeric', hour: '2-digit', minute: '2-digit',
  }).format(instant)
}

export function monitorTime(time: string, local: boolean | undefined, language: string) {
  const utc = time.replace('T', ' ').replace('Z', ' UTC')
  const instant = new Date(time)
  if (!local || Number.isNaN(instant.getTime())) return utc
  return new Intl.DateTimeFormat(language, {
    year: 'numeric', month: 'short', day: 'numeric', hour: '2-digit', minute: '2-digit',
    second: '2-digit', timeZoneName: 'shortOffset',
  }).format(instant)
}

export async function removeWake(cell: MonitorCell, t: (key: string) => string, reload: () => void) {
  const action = cell.remove
  if (!action) return
  const source = window.location.href
  if (!await confirmAction({ title: t('Remove queued wake-up'), message: t('Remove this queued wake-up? The completed workflow and its history will be kept.'), confirmLabel: t('Remove'), cancelLabel: t('Cancel'), danger: true }) || window.location.href !== source) return
  try {
    const { response } = await requestJSON(action.url, 'POST', { confirmation: action.confirmation })
    if (!response.ok) notify({type: 'error', message: t(response.status === 409 ? 'The task has changed. Nothing was removed.' : 'The operation could not be completed.')})
  } catch {
    notify({type: 'warning', message: t('Could not verify the result. Refreshing the queue.')})
  }
  reload()
}

export async function runMonitorAction(cell: MonitorCell, t: (key: string) => string, reload: () => void) {
  const action = cell.action
  if (!action) return
  const source = window.location.href
  if (action.confirmMessage) {
    const ok = await confirmAction({
      title: t(action.confirmTitle || cell.key || 'Confirm action'),
      message: t(action.confirmMessage),
      confirmLabel: t(action.confirmLabel || cell.key || 'Confirm'),
      cancelLabel: t('Cancel'),
      danger: action.danger === true,
    })
    if (!ok || window.location.href !== source) return
  }
  try {
    const { response } = await requestJSON(action.url, 'POST', {})
    if (!response.ok) {
      notify({ type: 'error', message: t(response.status === 409 ? 'The task has changed.' : 'The operation could not be completed.') })
    }
  } catch {
    notify({ type: 'warning', message: t('Could not verify the result. Refreshing the queue.') })
  }
  reload()
}
