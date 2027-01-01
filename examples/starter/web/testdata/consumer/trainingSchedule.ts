interface Session {
  id: string
  href: string
  values: { title: string; room: string; status: string }
}

interface Publication {
  preview: string
  publish: string
}

export interface TrainingData<Section> {
  gridKey: string
  rows: Session[]
  target?: Publication & { id: string; handouts: string; draft: string; sections: Record<'heading' | 'venue', Section> }
}

export const columns = [
  { key: 'title', label: 'Title' },
  { key: 'room', label: 'Room' },
  { key: 'status', label: 'Status' },
]

export const sections = [
  { key: 'heading', save: 'Save title' },
  { key: 'venue', save: 'Save room' },
] as const

// Merge only confirmed values. Each editor owns its unsaved fields.
export function updateSession(rows: Session[], id: string, values: Record<string, unknown>) {
  return rows.map(row => row.id !== id ? row : {
    ...row, values: {
      title: String(values.title ?? row.values.title),
      room: String(values.room ?? row.values.room),
      status: String(values.status ?? row.values.status),
    },
  })
}

type Request = <T>(url: string, options: { method: 'GET' | 'POST'; body?: unknown; signal: AbortSignal }) =>
  Promise<{ response: Response; data: T }>

export function publication(request: Request, target?: Publication) {
  async function send<T>(route: keyof Publication, signal: AbortSignal, body: unknown) {
    if (!target) throw new Error('Choose a session first.')
    const { response, data } = await request<T>(target[route], { method: 'POST', signal, body })
    return { status: response.status, data }
  }
  return {
    preview: ({ signal }: { signal: AbortSignal }) =>
      send<{ version: string; summary: string }>('preview', signal, {}),
    apply: ({ signal, version }: { signal: AbortSignal; version: string }) =>
      send<{ applied: boolean }>('publish', signal, { version }),
  }
}

export const materials = ['handout', 'recording'] as const
export type Material = typeof materials[number]
export type Attachment = {
  status: 'created' | 'resumed' | 'denied' | 'unknown' | 'checking' | 'processing' | 'ready' | 'failed'
  check?: () => Promise<void>
}

// Each input owns its transfer. Handouts attach to the draft directly. A
// recording also needs a separate, authorized read of the host's media job.
export function materialUpload(kind: Material, ownerScope: string | undefined, row: TrainingData<unknown>['target'],
  request: Request, report: (result: Attachment) => void) {
  const recording = kind === 'recording'
  const draft = row && (recording ? row.draft + '/recording' : row.draft)
  let attempt = 0
  return {
    ownerScope,
    endpoint: row && (recording ? row.draft + '/recordings' : row.handouts),
    target: row && (recording ? 'recording:' : 'training:') + row.id,
    async onSession(session: { kind: 'created' | 'resumed'; target: string; uploadUrl: string }, signal?: AbortSignal) {
      if (!draft || !signal || signal.aborted) return
      const ticket = ++attempt
      const current = () => !signal.aborted && ticket === attempt
      const check = async () => {
        if (!current()) return
        report({ status: 'checking' })
        const result = await request<{ processing?: string }>(draft, { method: 'GET', signal }).catch(() => undefined)
        if (!current()) return
        const status = result?.response.ok && result.data?.processing
        if (status === 'ready' || status === 'failed') report({ status })
        else report({ status: status === 'pending' ? 'processing' : 'unknown', check })
      }
      const result = await request(draft, { method: 'POST', body: session, signal }).catch(() => undefined)
      if (!current()) return
      if (result?.response.ok) report({ status: session.kind, check: recording ? check : undefined })
      else if (result && [401, 403, 404, 422].includes(result.response.status)) report({ status: 'denied' })
      else report({ status: 'unknown' })
    },
  }
}

export function materialLabels(locale?: string) {
  const ru = locale === 'ru'
  return {
    panel: ru ? 'Материалы черновика' : 'Draft materials',
    handout: ru ? 'Раздаточный материал' : 'Handout',
    recording: ru ? 'Видеозапись' : 'Recording',
    progress: ru ? 'Ход загрузки' : 'Upload progress',
    pause: ru ? 'Приостановить' : 'Pause',
    resume: ru ? 'Продолжить' : 'Resume',
    cancel: ru ? 'Отменить' : 'Cancel',
    complete: ru ? 'Файл загружен' : 'Upload complete',
    transfer: ru ? 'Передача завершена' : 'Transfer complete',
    check: ru ? 'Проверить обработку' : 'Check processing',
    error: ru ? 'Не удалось подтвердить загрузку. Проверьте черновик перед повтором.' :
      'Upload not confirmed. Check the draft before retrying.',
    attachment(kind: Material, status: Attachment['status']) {
      if (kind === 'handout' && status === 'created') return ru ? 'Загрузка материала начата' : 'Draft handout created'
      if (kind === 'handout' && status === 'resumed') return ru ? 'Загрузка материала продолжена' : 'Draft handout resumed'
      return {
        created: ru ? 'Загрузка записи начата' : 'Recording started',
        resumed: ru ? 'Загрузка записи продолжена' : 'Recording resumed',
        denied: ru ? 'Не удалось прикрепить файл.' : 'Could not attach the file.',
        unknown: ru ? 'Результат не подтверждён. Проверьте черновик.' : 'Result unconfirmed. Check the draft.',
        checking: ru ? 'Проверка записи…' : 'Checking recording…',
        processing: ru ? 'Запись обрабатывается' : 'Processing recording',
        ready: ru ? 'Запись готова' : 'Recording ready',
        failed: ru ? 'Не удалось обработать запись.' : 'Recording processing failed.',
      }[status]
    },
  }
}
