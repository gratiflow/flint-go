import assert from 'node:assert/strict'
import test from 'node:test'
import type { ListProps, ListRecord } from '../src/shared/contracts.ts'
import { formBackground } from '../src/shared/presentation.ts'
import { recordActionControls } from '../src/shared/recordActions.ts'
import { createResourceList } from '../src/shared/resourceList.ts'

const field = { key: 'name', label: 'Name', kind: 'text', read: true, create: false, update: false,
  required: false, nullable: false, filter: true, sortable: true }
const makeRow = (id: string, allowed = true): ListRecord => ({
  id, values: { name: id, amount: 0 }, revision: '1', editUrl: allowed ? '/orders/' + id : undefined,
})
const base: ListProps = {
  resource: { key: 'orders', title: 'Orders', canCreate: false, url: '/orders',
    fields: [field, { ...field, key: 'amount' }, { ...field, key: 'hidden', hideOnIndex: true }, { ...field, key: 'denied', read: false }],
    filters: [{ key: 'q', kind: 'search', label: 'Search' }, field, { key: 'open', label: 'Open', kind: 'toggle' },
      { key: 'tags', label: 'Tags', kind: 'multiselect' }, { key: 'amount', label: 'Amount', kind: 'int_range' }],
  },
  page: 1, total: -1, pageSize: 3, rows: [makeRow('1'), makeRow('2', false), makeRow('3')],
  bulkUpdates: [{ url: '/mark', label: 'Mark' }],
}
type FormVisit = { onBeforeUpdate(page: { component: string, props: object }): void }

function setup(props: ListProps, onVisit?: (options?: FormVisit) => void) {
  const visits: string[] = []
  const events = new EventTarget()
  const counts = new Map<string, number>()
  const router = {
    on(name: string, listener: EventListener) {
      counts.set(name, (counts.get(name) ?? 0) + 1)
      events.addEventListener(name, listener)
      return () => {
        counts.set(name, counts.get(name)! - 1)
        events.removeEventListener(name, listener)
      }
    },
    get(url: string) { visits.push(url) },
    visit(url: string, options?: FormVisit) { visits.push(url); onVisit?.(options) },
  } as unknown as Parameters<typeof createResourceList>[1]
  const store = createResourceList(props, router, 'en', row => visits.push('detail:' + row.id))
  const stop = store.mount()
  const list = () => store.getSnapshot().list
  return { store, list, stop, visits, counts, sync: (page: ListProps) => store.sync(page, 'en') }
}

test('loaded checks intersect current grants and never reappear after removal or revocation', () => {
  const feed = (data: ListRecord[]): ListProps => ({ ...base, rows: undefined, gridScroll: { data }, bulkUpdates: [{ ...base.bulkUpdates![0] }] })
  const { list, sync, stop, visits } = setup(feed([]))
  list().selection.selectLoaded()
  assert.equal(list().selection.count, 0)
  sync(feed([makeRow('1')]))
  list().selection.selectLoaded()
  list().selection.selectLoaded()
  const old = list().rowActions(list().rows[0]).find(command => command.key === 'builtin:edit')!
  sync(feed(base.rows!))
  assert.equal(list().selection.count, 1)
  assert.equal(list().selection.isSelected(list().rows[0]), true)
  assert.equal(list().selection.canSelect(list().rows[1]), false)
  list().selection.toggle(list().rows[1])
  assert.equal(list().selection.count, 1)
  list().selection.selectLoaded()
  assert.equal(list().selection.count, 2)
  sync({ ...feed([makeRow('1', false), makeRow('3')]), sort: { key: 'name', direction: 'descending' } })
  old.run()
  assert.deepEqual(visits, [])
  assert.equal(list().selection.count, 1)
  sync(feed([makeRow('1')]))
  sync(feed(base.rows!))
  assert.equal(list().selection.count, 0)
  assert.deepEqual(list().bulkActions, [])
  list().selection.selectLoaded()
  sync({ ...feed(base.rows!), filters: { q: 'a' } })
  assert.equal(list().selection.count, 0)
  stop()
})

test('ordinary row replacement resets selection, rendering and a frozen batch do not broaden it', () => {
  const { store, list, stop, sync, counts, visits } = setup(base)
  const off = [store.subscribe(() => {}), store.subscribe(() => {})]
  assert.deepEqual(visits, [])
  assert.equal(counts.get('start'), 1)
  const row = list().rows[0]
  list().selection.toggle(row)
  sync({ ...base })
  assert.equal(list().selection.count, 1)
  store.setBatchSelection([row.id])
  sync({ ...base, rows: base.rows!.slice(1) })
  assert.equal(list().selection.count, 0)
  assert.deepEqual(store.getSnapshot().batchSelection, ['1'])
  store.setBatchSelection()
  list().selection.toggle(row)
  assert.equal(list().selection.count, 0)
  const command = list().rowActions(list().rows[1]).find(item => item.key === 'builtin:edit')!
  assert.equal(command.href, '/orders/3')
  stop()
  command.run()
  list().search('obsolete')
  off.forEach(unsubscribe => unsubscribe())
  assert.deepEqual(visits, [])
  assert.ok([...counts.values()].every(count => !count))
})

test('visible columns and a current readable row are both required, even for an explicit cell', () => {
  const row = { ...makeRow('1'), values: { name: 'one', amount: 0, hidden: 1, denied: 2 } }
  const missing = { ...makeRow('2'), values: { name: 'two' } }
  const { store, list, stop, sync } = setup({ ...base, rows: [row, missing] })
  const cell = (record: ListRecord, key: string) => store.getSnapshot().cell(record, key)
  assert.equal(cell(row, 'denied'), undefined)
  assert.equal(cell(row, 'hidden'), undefined)
  assert.equal(cell(missing, 'amount'), undefined)
  assert.equal(cell({ ...row }, 'name'), undefined)
  store.grid.update({ columns: [{ key: 'amount', hidden: true }] })
  assert.equal(cell(row, 'amount'), undefined)
  assert.deepEqual(list().visibleFields.map(f => f.key), ['name'])
  store.grid.update({ columns: [{ key: 'amount' }] })
  assert.equal(cell(row, 'amount')?.row.values.amount, 0)
  assert.deepEqual(list().visibleFields.map(f => f.key), ['amount', 'name'])
  sync({ ...base, rows: [row], resource: { ...base.resource, fields: [field] } })
  assert.equal(cell(row, 'amount'), undefined)
  stop()
})

test('public criteria keep explicit false, exact empty, ranges and arrays without applying drafts or guessing cursors', () => {
  const { list, visits, stop, store } = setup({ ...base, filters: { q: 'ab', open: 'true' }, gridPager: { next: '/orders?cursor=a%2Fb' } })
  list().applyFilters({ name: '', tags: ['red', 'green', 'red'], amount: { from: 0, to: 5 }, open: false, unknown: 'ignored' })
  assert.equal(visits[0], '/orders?filter.q=ab&filter.name=&filter.open=false&filter.tags=red%2Cgreen&filter.amount=0..5')
  list().applyFilters({ open: null })
  assert.equal(visits[1], '/orders?filter.q=ab')
  list().search(' xy ')
  assert.equal(visits[2], '/orders?filter.q=xy&filter.open=true')
  assert.equal(list().query.search, 'ab')
  list().sortBy('unknown')
  list().pager.next!()
  assert.equal(visits[3], '/orders?cursor=a%2Fb')
  assert.equal(list().pager.total, undefined)
  store.setLoadMore(() => visits.push('more'))
  list().pager.loadMore!()
  store.setLoadMore(undefined, true)
  assert.equal(list().pager.loadMore, undefined)
  assert.deepEqual(visits.slice(4), ['more'])
  stop()
})

for (const edit of ['page', 'modal', 'drawer'] as const) {
  test('the public edit button uses the configured ' + edit + ' and preserves the list query', t => {
    Object.defineProperty(globalThis, 'window', { configurable: true, value: { scrollY: 72 } })
    t.after(() => { Reflect.deleteProperty(globalThis, 'window') })
    const resource = { ...base.resource, presentation: { edit } }
    const form = { ...resource }
    const unrelated = { ...resource }
    const trigger = { id: 'edit-order-1', closest: () => null } as unknown as HTMLElement
    const { list, visits, stop } = setup({ ...base, resource, formQuery: 'filter.name=Desk&page=3' }, options => {
      const component = 'Flint/Resources/Form'
      options?.onBeforeUpdate({ component, props: { resource: unrelated, mode: 'edit', record: { id: '2' } } })
      options?.onBeforeUpdate({ component, props: { resource: form, mode: 'edit', record: { id: '1' } } })
    })
    t.after(stop)
    const command = list().rowActions(list().rows[0]).find(item => item.key === 'builtin:edit')!
    assert.equal(command.href, '/orders/1?filter.name=Desk&page=3')
    command.run(trigger)
    assert.deepEqual(visits, [command.href])
    assert.equal(formBackground(unrelated), undefined)
    const background = formBackground(form)
    if (edit === 'page') assert.equal(background, undefined)
    else {
      assert.equal(background?.surface, edit)
      assert.equal(background?.position.top, 72)
      assert.equal(background?.position.triggerId, trigger.id)
    }
  })
}

test('opening a row never runs an application command named view, even when viewing is unavailable', () => {
  const grant = { key: 'view', url: '/orders/1/confirm' }
  const row = { ...makeRow('1'), recordActions: [grant] }
  const page = { ...base, recordActions: [{ key: 'view', label: 'Confirm', danger: true }], rows: [row] }
  const { store, list, sync, visits, stop } = setup(page)
  list().open(row)
  assert.deepEqual(visits, ['detail:1'])
  assert.deepEqual(list().rowActions(row).map(item => item.key), ['view', 'builtin:view', 'builtin:edit'])
  const hidden = { ...row, viewMode: 'unavailable' as const }
  sync({ ...page, rows: [hidden] })
  list().open(hidden)
  assert.deepEqual(visits, ['detail:1'])
  assert.equal(store.actions.getState().actionForm, undefined)
  list().rowActions(hidden).find(item => item.key === 'view')!.run()
  assert.equal(store.actions.getState().actionForm?.control.url, grant.url)
  stop()
})

test('row and bulk dialogs cannot submit revoked grants, changed revisions or replaced endpoints', async t => {
  const row = { ...makeRow('1'), recordActions: [{ key: 'ship', url: '/orders/1/ship' }] }
  const page = { ...base, recordActions: [{ key: 'ship', label: 'Ship', danger: true, bulkUrl: '/orders/ship' }], rows: [row] }
  const fetch = t.mock.method(globalThis, 'fetch', async () => Response.json({}, { status: 403 }))
  for (const bulk of [false, true]) {
    for (const change of [
      { rows: [makeRow('1')] }, { rows: [{ ...row, revision: '2' }] }, { recordActions: [] },
      { rows: [{ ...row, recordActions: [{ ...row.recordActions[0], disabled: 'On hold' }] }] },
      bulk ? { recordActions: [{ ...page.recordActions[0], bulkUrl: '/other' }] }
        : { rows: [{ ...row, recordActions: [{ key: 'ship', url: '/other' }] }] },
    ]) {
      const { store, list, sync, stop } = setup(page)
      if (bulk) list().selection.selectLoaded()
      const commands = bulk ? list().bulkActions : list().rowActions(row)
      commands.find(item => item.key === 'ship')!.run()
      const dialog = store.actions.getState().actionForm
      assert.equal(dialog?.control.action.key, 'ship')
      sync({ ...page, rows: [{ ...row }] })
      assert.equal(store.actions.getState().actionForm, dialog)
      const next = { ...page, ...change }
      sync(next)
      assert.equal(store.actions.getState().actionForm, undefined)
      await store.actions.submitAction(next)
      stop()
    }
  }
  assert.equal(fetch.mock.callCount(), 0)
})

test('filtering updates by permission never retargets a row or bulk command key', () => {
  const approve = { url: '/orders/bulk-update/approve', label: 'Approve' }
  const cancel = { url: '/orders/bulk-update/cancel', label: 'Cancel' }
  const page = (updates: typeof approve[]): ListProps => ({
    ...base, bulkUpdates: updates, rows: [{ ...makeRow('1'), rowActions: updates }],
  })
  const { list, sync, stop } = setup(page([approve, cancel]))
  const keys = () => {
    list().selection.selectLoaded()
    return [list().bulkActions, list().rowActions(list().rows[0])].map(commands =>
      commands.map(item => item.key).filter(key => key.startsWith('builtin:update:')))
  }
  const before = ['builtin:update:approve', 'builtin:update:cancel']
  assert.deepEqual(keys(), [before, before])
  sync(page([cancel]))
  assert.deepEqual(keys(), [['builtin:update:cancel'], ['builtin:update:cancel']])
  stop()
})

test('detail actions honor inline editing and export locks including a directly opened record', () => {
  const row = { ...makeRow('4'), recordActions: [{ key: 'ship', url: '/orders/4/ship' }] }
  const page = { ...base, openRecord: row, recordActions: [{ key: 'ship', label: 'Ship', danger: true }] }
  const { store, list, stop } = setup(page)
  const detail = () => {
    const snapshot = store.getSnapshot()
    const control = recordActionControls(snapshot.catalog, row, 'en')[0]
    return snapshot.actionCommand(control)
  }
  const saved = detail()
  const finish = store.trackEditor()
  assert.equal(list().editingCell, true)
  assert.equal(detail().disabled, true)
  saved.run()
  assert.equal(store.actions.getState().actionForm, undefined)
  finish()
  assert.equal(list().editingCell, false)
  const exporter = store.getSnapshot().exporter
  exporter.start()
  assert.equal(detail().disabled, true)
  saved.run()
  assert.equal(store.actions.getState().actionForm, undefined)
  exporter.exit()
  detail().run()
  assert.equal(store.actions.getState().actionForm?.control.row, row)
  stop()
})
