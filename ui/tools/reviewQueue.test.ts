import assert from 'node:assert/strict'
import test from 'node:test'
import { createReviewQueue, reviewLabels, type Review } from '../../examples/starter/web/testdata/consumer/pages/reports.ts'

const first: Review = {
  author: 'Alex', authorHandle: '@alex', title: 'Desk', body: 'Quiet', published: false,
  url: '/office/reviews/1', approveUrl: '/office/reviews/1/approve', fileUrl: '/office/reviews/1/file',
}
const second: Review = {
  author: 'Nina', authorHandle: '@nina', title: 'Coffee', body: 'Great', published: false,
  url: '/office/reviews/2', approveUrl: '/office/reviews/2/approve',
}
const labels = reviewLabels('en')
const success = { response: { ok: true }, data: { published: true } }

function setup(rows = [first, second]) {
  const result = Promise.withResolvers<typeof success>()
  const requests: { method: string, url: string, signal: AbortSignal }[] = []
  const effects: unknown[] = []
  const queue = createReviewQueue(rows, {
    panelRequest(url, options) {
      requests.push({ ...options, url })
      return result.promise
    },
    notify: notice => effects.push(notice),
    refreshNavigationBadges: () => effects.push('badges'),
    refreshNotificationCenter: () => effects.push('inbox'),
  })
  const release = queue.listen(state => assert.equal(state, queue.state))
  return { queue, release, result, requests, effects }
}

test('opening, filtering and dismissing only use rows offered by the host and never dispatch', async () => {
  const readOnly = { ...second, approveUrl: undefined }
  const published = { ...first, published: true, approveUrl: undefined }
  const { queue, result, requests, effects } = setup([readOnly, published])
  result.resolve(success)
  queue.select(readOnly)
  assert.equal(queue.state.selected, readOnly)
  await queue.approve(readOnly, labels)
  queue.filter('published')
  assert.equal(queue.state.selected, undefined)
  assert.deepEqual(queue.state.rows, [published])
  queue.select(first)
  assert.equal(queue.state.selected, undefined)
  await queue.approve(first, labels)
  queue.filter('pending')
  assert.deepEqual(queue.state.rows, [readOnly])
  queue.select(readOnly)
  queue.select()
  assert.equal(queue.state.filter, 'pending')
  assert.equal(queue.state.selected, undefined)
  assert.deepEqual([requests, effects], [[], []])
  assert.deepEqual(reviewLabels('ru').tabs.map(tab => tab.label), ['Отзыв', 'Автор', 'Файлы'])
})

test('one explicit approval removes only its pending row and preserves a later selection', async () => {
  const { queue, result, requests, effects } = setup()
  queue.select(first)
  const saving = queue.approve(first, labels)
  assert.equal(queue.state.pending, true)
  const duplicate = queue.approve(first, labels)
  queue.select()
  queue.filter('pending')
  queue.select(second)
  assert.equal(queue.state.selected?.fileUrl, undefined)
  result.resolve(success)
  await Promise.all([saving, duplicate])
  assert.equal(queue.state.pending, false)
  assert.equal(queue.state.selected, second)
  assert.equal(queue.state.filter, 'pending')
  assert.deepEqual(queue.state.rows, [second])
  assert.deepEqual(effects, [{ type: 'success', message: 'Review approved.' }, 'badges', 'inbox'])
  queue.filter('published')
  assert.deepEqual(queue.state.rows, [{ ...first, published: true, approveUrl: undefined }])
  await queue.approve(first, labels)
  assert.deepEqual(requests.map(({ method, url }) => [method, url]), [['POST', first.approveUrl]])
})

test('approving the last pending review dismisses it without resetting the filter', async () => {
  const { queue, result } = setup([first])
  queue.filter('pending')
  queue.select(first)
  result.resolve(success)
  await queue.approve(first, labels)
  assert.deepEqual(queue.state, { filter: 'pending', rows: [], selected: undefined, pending: false })
  queue.filter('all')
  assert.equal(queue.state.rows[0].published, true)
  assert.equal(queue.state.rows[0].approveUrl, undefined)
})

test('failed or incomplete replies never claim publication or refresh the inbox', async () => {
  for (const reply of [{ ...success, response: { ok: false } }, { ...success, data: { published: false } }, null]) {
    const { queue, result, requests, effects } = setup()
    queue.select(first)
    const saving = queue.approve(first, reviewLabels('ru'))
    if (reply) result.resolve(reply)
    else result.reject(new Error('Disconnected'))
    await saving
    assert.equal(queue.state.selected, first)
    assert.equal(queue.state.pending, false)
    assert.equal(requests.length, 1)
    assert.deepEqual(effects, [{ type: 'error', message: 'Обновите страницу, чтобы проверить статус отзыва.' }])
  }
})

test('leaving the queue retires a late reply even when transport ignores cancellation', async () => {
  const { queue, result, release, requests, effects } = setup()
  const saving = queue.approve(first, labels)
  release()
  assert.equal(requests[0].signal.aborted, true)
  result.resolve(success)
  await saving
  await queue.approve(second, labels)
  assert.equal(requests.length, 1)
  assert.deepEqual(queue.state.rows, [first, second])
  assert.deepEqual(effects, [])
})
