import type { Router } from '@inertiajs/core'
import { nextSort, type GridColumn, type GridSort } from '../datagrid/contract.ts'
import { visibleGridColumns } from '../datagrid/layout.ts'
import { collectionDialog, createCollectionActionButton, type CollectionActionButtonProps } from './collectionActionButton.ts'
import type { BulkUpdateAction, Field, ListProps, ListRecord } from './contracts.ts'
import { columnMinimum, confirmBatch } from './gridControls.ts'
import { createGridViews, gridQueryHint, gridScope, resourceListPager, type GridViewsState } from './gridViews.ts'
import {
  appliedSearchFilters, canBulkUpdate, createListActions, filterChoiceLabel, formQuerySuffix, listFilterURL, listResult, listSearchFilters,
  listSelectionScope, pageURL, rowActionGroups, rowClickHandler, selectableRows, watchListNavigation,
  withoutListFilter, type ResourceListFilters,
} from './list.ts'
import type { WidgetSource } from './widgetPage.ts'
import { createListExport, exportChecks, exportScope, keepListExport, resumeListExport } from './listExport.ts'
import { hostLabel, localized, translate, type Language } from './locale.ts'
import { afterListReset, visitResourceForm } from './presentation.ts'
import { actionCatalog, collectionActionControl, recordActionControls, type ActionControl } from './recordActions.ts'

export type { ResourceListFilters }
export type ResourceListRow = Readonly<Pick<ListRecord, 'id' | 'values'>>

export interface ListCommand {
  readonly key: string
  readonly label: string
  readonly disabled: boolean
  readonly reason?: string
  readonly href?: string
  run(trigger?: HTMLElement): void
}

export interface ResourceListQuery {
  readonly search: string
  readonly filters: Readonly<Record<string, string>>
  readonly sort?: GridSort
  readonly pageSize: number
}

export interface ResourceListPager {
  readonly page: number
  readonly pageSize: number
  readonly total?: number
  readonly first?: () => void
  readonly previous?: () => void
  readonly next?: () => void
  readonly loadMore?: () => void
  readonly loading: boolean
  readonly sizes: readonly number[]
  resize(size: number): void
}

export interface ResourceListViews {
  readonly items: readonly GridViewsState['views'][number][]
  readonly active: string
  readonly busy: boolean
  readonly canSave: boolean
  readonly error?: string
  select(id: string): void
  reset(): void
  save(name: string): void
  rename(id: string, name: string): void
  overwrite(id: string): void
  remove(id: string): void
  setDefault(id: string): void
}

export interface ResourceListSelection {
  readonly count: number
  canSelect(row: ResourceListRow): boolean
  isSelected(row: ResourceListRow): boolean
  toggle(row: ResourceListRow): void
  selectLoaded(): void
  clear(): void
}

export interface ResourceListController {
  readonly rows: readonly ResourceListRow[]
  readonly visibleFields: readonly Field[]
  readonly query: ResourceListQuery
  readonly pager: ResourceListPager
  readonly views: ResourceListViews
  readonly selection: ResourceListSelection
  readonly busy: boolean
  readonly editingCell: boolean
  readonly needsRefresh: boolean
  readonly error?: string
  search(value: string): void
  applyFilters(values: ResourceListFilters): void
  clearFilters(): void
  sortBy(key: string): void
  refresh(): Promise<void>
  open(row: ResourceListRow): void
  rowActions(row: ResourceListRow): readonly ListCommand[]
  readonly bulkActions: readonly ListCommand[]
  readonly collectionActions: readonly ListCommand[]
}

type ListRouter = Pick<Router, 'on' | 'get' | 'reload' | 'visit'>

function requiredFilterLabels({ requiredFilters, requiredFilterLabels: labels, resource, inlineChoices }: ListProps, language: Language) {
  return Object.entries(requiredFilters ?? {}).map(([key, input]) => {
    const raw = String(input)
    const field = resource.fields.find(item => item.key === key)
    const filter = labels && Object.hasOwn(labels, key) ? labels[key] : undefined
    const source = filter ?? field
    const label = source && hostLabel(language, source.label, source.labels)
    const badge = field?.badges && Object.hasOwn(field.badges, raw) ? field.badges[raw] : undefined
    const choices = inlineChoices && Object.hasOwn(inlineChoices, key) ? inlineChoices[key] : undefined
    const declared = filter?.choice ?? badge
    // Keep an inline relation's person or record name literal.
    const record = choices?.find(item => item.value === raw)
    const value = declared ? filterChoiceLabel(resource, key, declared, language)
      : record && localized(language, record.label, record.labels)
    return { key, label: label || key, value: value || (raw === '' ? translate(language, 'Empty string') : raw) }
  })
}

// Legacy updates carry their identifier in the server endpoint. Positions
// change when a policy removes a preceding action from the response.
export function updateCommandKey(action: BulkUpdateAction) {
  const match = /\/bulk-update\/([a-z][a-z0-9-]*)$/.exec(action.url)
  return 'builtin:update:' + (match?.[1] ?? action.url)
}

// One store per mounted resource and workspace. Blocks observe the same
// snapshot and never register their own Inertia listeners.
export function createResourceList(initial: ListProps, router: ListRouter, locale: Language, view: (row: ListRecord) => void, widget?: WidgetSource) {
  let props = initial
  let language = locale
  const actions = createListActions(router, {
    widget, currentPage: () => props,
    selection: () => ids,
    canConfirm: (): boolean => active && !current.blocked && !editingCells && !current.exportState.ids && !current.collectionState.draft,
  })
  const query: ListRouter['get'] = (url, data, options) => {
    if (widget) widget.navigate(String(url))
    else router.get(url, data, options)
  }
  // Widget props can outlive the language in which they were fetched.
  const gridProps = () => props.locale === language ? props : { ...props, locale: language }
  const grid = createGridViews(gridProps(), url => query(url))
  const collection = createCollectionActionButton()
  let collectionKey: string | undefined
  let exportKey = exportScope(props)
  const exporter = widget ? createListExport() : resumeListExport(router, exportKey)
  const listeners = new Set<() => void>()
  let active = false
  let navigating = false
  let editingCells = 0
  let batchSelection: string[] | undefined
  let importTrigger: HTMLButtonElement | undefined
  let loadMore: (() => void) | undefined
  let loading = false
  let ids = new Set<string>()
  let scope = listSelectionScope(props)
  let eligible = selectableRows(props)
  let current = snapshot()

  function syncEditing() {
    if (active) widget?.setEditing(!!(editingCells || batchSelection || importTrigger || current.state.actionForm || current.collectionState.draft))
  }

  function publish() {
    current = snapshot()
    syncEditing()
    for (const listener of listeners) listener()
  }

  function selectedRows() {
    return eligible.filter(row => ids.has(row.id))
  }

  function collectionProps(): CollectionActionButtonProps {
    const state = actions.getState()
    const exp = exporter.getState()
    return {
      action: props.collectionActions?.find(item => item.key === collectionKey && item.url) ?? null,
      selectedRecords: selectedRows(),
      disabled: state.busy || state.needsRefresh || navigating || !!batchSelection || !!exp.ids || exp.busy || !!editingCells || grid.getSnapshot().busy,
      onCommitted: widget?.committed,
      async onRefresh() {
        await actions.refreshAfterCollection(props)
        select([])
      },
    }
  }

  function select(next: Iterable<string>) {
    ids = new Set(next)
    collection.sync(collectionProps())
    publish()
  }

  function setBatchSelection(next?: string[]) {
    batchSelection = next
    publish()
  }

  function check(checked: boolean, id?: string) {
    const { checks, blocked, exportBusy, exportState } = current
    if (!active || (exportState.ids ? exportBusy : blocked) || id !== undefined && !checks.page.has(id)) return false
    if (exportState.ids) return exporter.toggle(id === undefined ? checks.page : [id], checked, props.exportMaxSelected!)
    if (id === undefined) select(checked ? checks.page : [])
    else select(checked ? [...ids, id] : [...ids].filter(key => key !== id))
    return true
  }

  function ready() {
    return active && !navigating && !grid.getSnapshot().busy && !actions.getState().busy
  }
  function navigate(url: string) {
    if (ready()) query(url, {}, { preserveScroll: true })
  }
  function sort(sort: GridSort) {
    if (!ready() || !current.columns.some(field => field.key === sort.key && field.sortable)) return
    query(pageURL({ ...props, sort }, gridQueryHint(grid.getSnapshot())), {}, { preserveState: true, preserveScroll: true })
  }
  function filter(values: ResourceListFilters | FormData) {
    if (active && !actions.getState().busy) query(listFilterURL(props, values, gridQueryHint(grid.getSnapshot())))
  }
  function reset(key?: string, index?: number) {
    if (!ready()) return
    const hint = gridQueryHint(grid.getSnapshot())
    const url = key === undefined ? pageURL({ ...props, filters: appliedSearchFilters(props) }, hint) : withoutListFilter(props, key, hint)
    query(url, {}, { onBeforeUpdate: afterListReset(props.resource, 'filters', index) })
  }

  function snapshot() {
    const page = props
    const { resource, total, pageSize } = page
    const { fields } = resource
    const state = actions.getState()
    const layoutState = grid.getSnapshot()
    const exportState = exporter.getState()
    const collectionState = collection.getState()
    const collectionInput = collectionProps()
    const pending = state.busy || navigating
    const busy = pending || layoutState.busy || exportState.busy ||
      collectionState.phase === 'applying' || collectionState.phase === 'calculating' || collectionState.phase === 'refreshing'
    const blocked = busy || state.needsRefresh || !!batchSelection || !!collectionState.phase
    const exportBusy = busy || !!batchSelection || !!editingCells || !!collectionState.phase
    const result = listResult(page, language, pending, state.error, gridQueryHint(layoutState))
    const { rows, searchField, searchValue } = result
    const columns = fields.filter(field => field.read && !field.hideOnIndex)
    const gridColumns: GridColumn[] = columns.map(field => ({
      key: field.key, tooltip: field.tooltip && translate(language, field.tooltip), label: localized(language, field.label, field.labels),
      minWidth: columnMinimum(field), sortable: field.sortable, image: field.display === 'avatar' || field.display === 'image' ? field.display : undefined,
    }))
    const visibleFields = visibleGridColumns(columns, layoutState.layout)
    const byKey = new Map(visibleFields.map(field => [field.key, field]))
    const records = new Map(rows.map(row => [row.id, row]))
    const record = (row: ResourceListRow) => records.get(row.id) === row ? records.get(row.id) : undefined
    function cell(row: ResourceListRow, key: string) {
      const field = byKey.get(key)
      const source = record(row)
      if (source && field && Object.hasOwn(source.values, key)) return { row: source, field }
    }
    const imports = page.importPreviewUrl && page.importFormats?.length
    const scopeHint = widget && (resource.canCreate || imports)
      ? translate(language, imports
        ? 'New records follow resource rules without list filters. Import updates existing records only within this queue.'
        : 'New records follow resource rules without list filters.')
      : undefined
    const selected = selectedRows()
    const checks = exportChecks(page, exportState.ids, eligible, selected)
    const catalog = actionCatalog(page)
    const canOpenDetail = fields.some(field => field.read && !field.hideOnDetail) || !!page.detailAttachments
    const suffix = formQuerySuffix(page)
    const handleRowClick = rowClickHandler(resource.presentation?.rowClick, rows, canOpenDetail ? view : undefined,
      url => router.get(url + suffix))
    const append = !!widget && page.gridAutoLoad !== undefined
    const navigation = resourceListPager(page, layoutState)
    const pager = append ? undefined : navigation
    const transition = (url?: string) => url ? () => { if (page === props) navigate(url) } : undefined
    const canCustomize = (): boolean => !widget?.node.disabledTools?.includes('views') && active && page === props && !current.exportBusy && !current.exportState.ids
    const personal = () => canCustomize() && grid.getSnapshot().canSave
    const t = (message: string, count?: number) => translate(language, message, { count: count ?? 0 })
    const picked = ids
    const locked = blocked || !!editingCells || !!exportState.ids || !!state.actionForm || !!collectionState.draft
    const canRun = (): boolean => active && page === props && picked === ids && !current.locked
    function command(key: string, label: string, execute: (trigger?: HTMLElement) => unknown,
      reason?: string, href?: string, resume = false): ListCommand {
      const disabled = !!reason || (resume ? !!collectionInput.disabled : locked)
      const pendingReason = state.needsRefresh ? 'Refresh the list before continuing.'
        : busy ? 'Loading…' : 'Finish the current operation first.'
      return {
        key, label, disabled, reason: reason || (disabled ? t(pendingReason) : undefined),
        href: disabled ? undefined : href,
        run(trigger) {
          if (disabled || !(resume ? active && page === props && !collectionProps().disabled && collectionKey === key : canRun())) return
          if (!trigger && typeof document !== 'undefined' && document.activeElement instanceof HTMLElement) trigger = document.activeElement
          void execute(trigger)
        },
      }
    }
    function actionCommand(control: ActionControl) {
      return command(control.action.key, control.label, trigger => actions.beginAction(page, control, trigger), control.disabled)
    }
    const collectionControls = (page.collectionActions ?? []).filter(item => item.url).map(action => {
      const control = collectionActionControl(action, language)
      const resume = collectionKey === action.key && !!collectionState.hidden
      const item = !action.plan && !action.selection ? actionCommand(control) : command(action.key, control.label, trigger => {
        if (!trigger) return
        collectionKey = action.key
        collection.begin(collectionProps(), trigger)
      }, undefined, undefined, resume)
      return { action, control, command: item }
    })
    function rowActions(input: ResourceListRow) {
      const row = record(input)
      if (!row || page !== props) return []
      const commands = recordActionControls(catalog, row, language).map(actionCommand)
      const kinds = rowActionGroups(resource, row, canOpenDetail).flatMap(group => group.actions)
      for (const kind of kinds) {
        if (kind === 'view') commands.push(command('builtin:' + kind, t('View'), () => row.viewUrl ? router.get(row.viewUrl + suffix) : view(row),
          undefined, row.viewUrl && row.viewUrl + suffix))
        if (kind === 'edit' && row.editUrl) {
          const href = row.editUrl + suffix
          commands.push(command('builtin:edit', t('Edit'), trigger => visitResourceForm(router, page, language, href, row, trigger), undefined, href))
        }
        if (kind === 'restore') commands.push(command('builtin:' + kind, t('Restore'), () => actions.restore(page, row)))
        if (kind === 'forceDelete') commands.push(command('builtin:' + kind, t('Delete permanently'), trigger => actions.confirmForceDelete(page, row, trigger)))
        if (kind === 'delete') commands.push(command('builtin:' + kind, t(resource.softDelete ? 'Move to trash' : 'Delete'), trigger => actions.confirmRemove(page, row, trigger)))
      }
      if (row.duplicateUrl) commands.push(command('builtin:duplicate', t('Create from record'), () => router.get(row.duplicateUrl!), undefined, row.duplicateUrl))
      row.rowActions?.forEach(item => commands.push(command(updateCommandKey(item), localized(language, item.label, item.labels),
        () => actions.runAction(page, row, item))))
      return commands
    }

    const selectedForTrash = selected.filter(row => row.deleteUrl)
    const selectedForRestore = selected.filter(row => row.restoreUrl)
    const selectedForForceDelete = selected.filter(row => row.forceDeleteUrl)
    const selectedForUpdate = selected.filter(canBulkUpdate)
    const bulkActions = selected.length ? recordActionControls(catalog, selected, language).map(actionCommand) : []
    if (page.bulkTrashUrl && selectedForTrash.length) bulkActions.push(command('builtin:trash', t('Move selected to trash ({count})', selectedForTrash.length),
      trigger => actions.confirmTrashSelected(page, selected, trigger)))
    if (page.bulkRestoreUrl && selectedForRestore.length) bulkActions.push(command('builtin:restore', t('Restore selected ({count})', selectedForRestore.length),
      trigger => confirmBatch(trigger ?? null, t('Restore'), selectedForRestore.length, selected.length,
        () => { if (canRun()) void actions.restoreSelected(page, selectedForRestore) })))
    if (page.bulkForceDeleteUrl && selectedForForceDelete.length) bulkActions.push(command('builtin:forceDelete', t('Delete selected permanently ({count})', selectedForForceDelete.length),
      trigger => actions.confirmForceDeleteSelected(page, selected, trigger)))
    if (selectedForUpdate.length) page.bulkUpdates?.forEach(item => {
      const label = localized(language, item.label, item.labels)
      bulkActions.push(command(updateCommandKey(item), label + ' (' + selectedForUpdate.length + ')',
        trigger => confirmBatch(trigger ?? null, label, selectedForUpdate.length, selected.length,
          () => { if (canRun()) void actions.updateSelected(page, item, selectedForUpdate) })))
    })
    if (page.batchEdit && selected.length) bulkActions.push(command('builtin:batchEdit', t('Batch edit') + ' (' + selected.length + ')',
      () => setBatchSelection(selected.map(row => row.id))))

    const list: ResourceListController = {
      rows, visibleFields, busy, editingCell: !!editingCells, needsRefresh: state.needsRefresh,
      error: state.error ? t(state.message) : undefined,
      query: { search: searchValue, filters: { ...page.filters }, sort: page.sort, pageSize },
      pager: {
        page: page.page, pageSize, total: total < 0 ? undefined : total,
        first: transition(pager?.first), previous: transition(pager?.previous), next: transition(pager?.next),
        loadMore: append && navigation?.next && !navigating ? widget.append
          : loadMore && !loading ? () => { if (page === props && ready() && !loading) loadMore?.() } : undefined,
        loading: append ? navigating : loading, sizes: pager?.sizes?.map(item => item.size) ?? [],
        resize(size) { transition(pager?.sizes?.find(item => item.size === size)?.url)?.() },
      },
      views: {
        items: layoutState.views, active: layoutState.active, canSave: !widget?.node.disabledTools?.includes('views') && layoutState.canSave, busy: layoutState.busy, error: layoutState.error || undefined,
        select(id) { if (canCustomize()) grid.select(id) },
        reset() { if (canCustomize()) grid.select('') },
        save(name) { if (personal()) grid.save(name) },
        rename(id, name) { if (personal()) grid.rename(id, name) },
        overwrite(id) { if (personal()) grid.overwrite(id) },
        remove(id) { if (personal()) grid.remove(id) },
        setDefault(id) { if (personal()) grid.setDefault(id) },
      },
      selection: {
        count: checks.checked.size,
        canSelect: row => !!record(row) && checks.page.has(row.id) && !(exportState.ids ? exportBusy : blocked),
        isSelected: row => !!record(row) && checks.checked.has(row.id),
        toggle(row) { if (current.record(row)) check(!current.checks.checked.has(row.id), row.id) },
        selectLoaded() { if (page === props) check(true) },
        clear() { if (page === props) exportState.ids ? exporter.clear() : check(false) },
      },
      search(term) {
        // A new search may supersede an unfinished filter visit.
        if (!active || actions.getState().busy || !searchField) return
        const filters = listSearchFilters(props.filters ?? {}, searchField.key, term)
        query(pageURL({ ...props, filters }, gridQueryHint(grid.getSnapshot())), {}, {
          onBeforeUpdate: term.trim() ? undefined : afterListReset(props.resource, 'search'),
        })
      },
      applyFilters: filter, clearFilters: () => reset(),
      sortBy(key) { sort(nextSort(key, props.sort)) },
      async refresh() {
        if (widget && editingCells) return widget.refresh()
        if (!ready()) return
        const phase = collection.getState().phase
        if (phase === 'refreshFailed') await collection.refresh(collectionProps())
        else if (!current.list.busy) await actions.refresh(props, !batchSelection)
      },
      open(row) {
        const target = current.record(row)
        if (!target || !ready()) return
        if (current.handleRowClick) current.handleRowClick(target)
        else if (rowActionGroups(props.resource, target, current.canOpenDetail).some(group => group.actions.includes('view'))) {
          if (target.viewUrl) router.get(target.viewUrl + formQuerySuffix(props))
          else view(target)
        }
      },
      rowActions, bulkActions, collectionActions: collectionControls.map(item => item.command),
    }
    return {
      list, result, state, layoutState, pager, columns, gridColumns, catalog, selected, checks, blocked,
      requiredFilters: requiredFilterLabels(page, language), scopeHint, pendingRefresh: widget?.getSnapshot().pendingRefresh,
      navigating, editingCells, batchSelection, importTrigger, exporter, exportState, exportBusy, exportKey,
      canOpenDetail, handleRowClick, collectionState, collectionKey, collectionControls,
      locked, actionCommand, collectionDialog: collectionDialog(collectionState, collectionInput, language),
      selectedForTrash, selectedForRestore, selectedForForceDelete, selectedForUpdate, cell, record,
    }
  }

  function sync(next: ListProps, locale: Language) {
    if (next === props && language === locale) return
    const nextScope = listSelectionScope(next)
    eligible = selectableRows(next)
    // Prune permanently. An ineligible ID must not reappear checked on a later refresh.
    ids = scope === nextScope && gridScope(props) === gridScope(next)
      ? new Set(eligible.filter(row => ids.has(row.id)).map(row => row.id)) : new Set()
    scope = nextScope
    props = next
    language = locale
    const key = exportScope(next)
    if (key !== exportKey) {
      exportKey = key
      exporter.reset()
      if (active && !widget) keepListExport(router, key, exporter)
    }
    actions.syncAction(next)
    collection.sync(collectionProps())
    grid.sync(gridProps())
    publish()
  }

  return {
    widget, actions, grid, collection, sync, filter, sort, navigate, removeFilter: reset, setBatchSelection,
    getSnapshot: () => current,
    subscribe(listener: () => void) {
      listeners.add(listener)
      return () => { listeners.delete(listener) }
    },
    mount() {
      active = true
      syncEditing()
      const stop = [
        grid.subscribe(publish), actions.subscribe(publish), exporter.subscribe(publish), collection.subscribe(publish),
        widget ? widget.subscribe(() => { navigating = !!widget.getSnapshot().loading; publish() }) : watchListNavigation(router, pending => {
          navigating = pending
          if (pending) {
            batchSelection = undefined
            importTrigger = undefined
            exporter.cancel()
          }
          publish()
        }),
      ]
      if (!widget) keepListExport(router, exportKey, exporter)
      grid.sync(gridProps())
      return () => {
        active = false
        // A denied read removes the list while its widget and Retry button stay mounted.
        widget?.setEditing(false)
        for (const off of stop) off()
        exporter.cancel()
        grid.dispose()
      }
    },
    setImportTrigger(trigger?: HTMLButtonElement) { importTrigger = trigger; publish() },
    setLoadMore(fetch?: () => void, pending = false) {
      const changed = !!loadMore !== !!fetch || loading !== pending
      loadMore = fetch
      loading = pending
      if (changed) publish()
    },
    trackEditor() {
      editingCells++
      publish()
      return () => { editingCells--; publish() }
    },
    changeCheck(control: HTMLInputElement, id?: string) {
      if (!check(control.checked, id)) {
        control.checked = id ? current.checks.checked.has(id) : current.checks.all
        control.indeterminate = !id && current.checks.some
      }
    },
    submitCollection: () => collection.submit(collectionProps()),
  }
}
