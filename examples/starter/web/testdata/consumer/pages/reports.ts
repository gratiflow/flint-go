export interface Metrics {
  period: 'week' | 'fortnight'
  daily: number[]
  peak: number
  total: number
  sources: { name: string, visits: number }[]
}

export interface Report {
  description: string
  metricsUrl: string
  metrics: Metrics
}

export function dailyVisits({ daily, peak }: Metrics) {
  return daily.map((visits, index) => {
    const age = daily.length - index
    const date = age === 1 ? 'Yesterday' : age + ' days ago'
    return {
      label: date + ' · ' + visits + (visits === 1 ? ' visit' : ' visits'),
      tick: '−' + age + 'd',
      height: (peak > 0 ? visits / peak * 100 : 0) + '%',
    }
  })
}

export interface Detail {
  author: string
  title: string
  body: string
  published: boolean
}

export interface Review extends Detail {
  authorHandle: string
  url: string
  fileUrl?: string
  approveUrl?: string
}

export function reviewLabels(locale?: string) {
  const ru = locale === 'ru'
  const review = ru ? 'Отзыв' : 'Review'
  const author = ru ? 'Автор' : 'Author'
  const pending = ru ? 'На проверке' : 'Pending'
  const published = ru ? 'Опубликовано' : 'Published'
  return {
    review, author, pending, published,
    queue: ru ? 'Очередь отзывов' : 'Review queue',
    publication: ru ? 'Публикация' : 'Publication',
    filter: ru ? 'Статус отзыва' : 'Review status',
    filters: [
      { key: 'all', label: ru ? 'Все отзывы' : 'All reviews' },
      { key: 'pending', label: pending }, { key: 'published', label: published },
    ],
    tabs: [
      { key: 'review', label: review }, { key: 'author', label: author },
      { key: 'files', label: ru ? 'Файлы' : 'Files' },
    ],
    preview: ru ? 'Просмотр' : 'Preview',
    download: ru ? 'Скачать пропуск' : 'Download visit pass',
    noFiles: ru ? 'Нет вложений.' : 'No attachments.',
    empty: ru ? 'Пока нет отзывов.' : 'No reviews yet.',
    noMatches: ru ? 'Нет отзывов с таким статусом.' : 'No reviews with this status.',
    approve: ru ? 'Одобрить' : 'Approve',
    success: ru ? 'Отзыв одобрен.' : 'Review approved.',
    failure: ru ? 'Обновите страницу, чтобы проверить статус отзыва.' : 'Reload to check the review status.',
  }
}

interface ReviewActions {
  panelRequest: (url: string, options: { method: 'POST', signal: AbortSignal }) =>
    Promise<{ response: { ok: boolean }, data: { published: boolean } }>
  notify: (notice: { type: 'success' | 'error', message: string }) => void
  refreshNavigationBadges: () => void
  refreshNotificationCenter: () => void
}

interface ReviewState {
  filter: string
  rows: Review[]
  selected?: Review
  pending: boolean
}

// The drawer uses the same authorized rows and the same explicit command as the list.
export function createReviewQueue(rows: Review[], sdk: ReviewActions) {
  let state: ReviewState = { filter: 'all', rows, pending: false }
  let update: ((state: ReviewState) => void) | undefined
  let active: AbortController | undefined

  function show(filter: string, selected?: Review) {
    const visible = filter === 'all' ? rows : rows.filter(row => (row.published ? 'published' : 'pending') === filter)
    state = {
      filter, rows: visible, pending: !!active,
      selected: selected && visible.includes(selected) ? selected : undefined,
    }
    update?.(state)
  }

  async function approve(row: Review, labels: ReturnType<typeof reviewLabels>) {
    if (!update || active || !state.rows.includes(row) || row.published || !row.approveUrl) return
    const request = new AbortController()
    active = request
    show(state.filter, state.selected)
    let published = false
    try {
      const result = await sdk.panelRequest(row.approveUrl, { method: 'POST', signal: request.signal })
      published = result.response.ok && result.data?.published === true
    } catch {
      // The write may have reached the server. Never infer publication or replay it here.
    }
    if (request.signal.aborted) return
    active = undefined
    if (published) {
      rows = rows.map(item => item === row ? { ...item, published: true, approveUrl: undefined } : item)
    }
    // A reply for a dismissed review must not close a different drawer.
    show(state.filter, state.selected)
    if (!published) {
      sdk.notify({ type: 'error', message: labels.failure })
      return
    }
    sdk.notify({ type: 'success', message: labels.success })
    sdk.refreshNavigationBadges()
    sdk.refreshNotificationCenter()
  }

  return {
    get state() { return state },
    listen(listener: (state: ReviewState) => void) {
      update = listener
      listener(state)
      return () => {
        update = undefined
        active?.abort()
        active = undefined
        state = { ...state, pending: false, selected: undefined }
      }
    },
    filter: (filter: string) => show(filter),
    select: (row?: Review) => show(state.filter, row),
    approve,
  }
}
