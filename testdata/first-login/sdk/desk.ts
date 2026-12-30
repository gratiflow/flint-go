import { panelFetch } from '@gratiflow/flint-react'

type Action = { url: string, method: string }
export type DocumentState = { title: string, writes: number, action: Action }
export type DeskData = {
  record: DocumentState, stream: string, file: string,
  public: string, user: string, group: string, forward: string, logout: string,
  reports?: { number: string, fixed: string, draft: string },
}

export const columns = [{ key: 'title', label: 'Document' }]

export function rows(title: string) {
  return [{ id: '17', values: { title }, actions: [{ key: 'edit', label: 'Edit title' }] }]
}

export async function rename(action: Action, title: string, saved: (next: DocumentState) => void,
  message: (text: string) => void) {
  const response = await panelFetch(action.url, {
    method: action.method, headers: { 'X-Desk-Action': 'rename' }, body: new URLSearchParams({ title }),
  })
  if (!response.ok) {
    message(response.status + ' ' + await response.text())
    return false
  }
  saved(await response.json())
  message('Saved')
  return true
}

export async function attachment(data: DeskData) {
  const response = await panelFetch(data.stream)
  const reader = response.body!.pipeThrough(new TextDecoderStream()).getReader()
  let progress = ''
  while (!progress.includes('\n')) {
    const { done, value } = await reader.read()
    if (done) throw new Error('Empty progress stream')
    progress += value
  }
  const file = await panelFetch(data.file)
  const content = await (await file.blob()).text()
  for (;;) {
    const { done, value } = await reader.read()
    if (done) break
    progress += value
  }
  return [progress, file.headers.get('Content-Disposition'), file.headers.get('X-Desk-Account'), content].join(' ')
}

export async function site(data: DeskData) {
  const result = []
  const override: RequestInit = { credentials: 'include', redirect: 'follow' }
  for (const [url, options] of [[data.public], [data.public, override], [data.user], [data.group]] as const) {
    const response = await panelFetch(url, options)
    result.push(response.ok ? await response.json() : response.status + ' ' + await response.text())
  }
  for (const [url, options] of [[data.public, { method: 'POST' }], [data.forward, override]] as const) {
    try {
      await panelFetch(url, options)
      result.push('unexpected request')
    } catch {
      result.push('blocked')
    }
  }
  if (data.reports) {
    const { number, fixed, draft } = data.reports
    result.push(await (await panelFetch(number)).text())
    for (const [url, method] of [[fixed, 'GET'], [number, 'POST']] as const) {
      try {
        await panelFetch(url, { method })
        result.push('unexpected report')
      } catch {
        result.push('blocked')
      }
    }
    result.push((await panelFetch(draft)).status)
  }
  return JSON.stringify(result)
}

export async function signOut(data: DeskData) {
  const response = await panelFetch(data.logout, { method: 'POST' })
  return String(response.status)
}
