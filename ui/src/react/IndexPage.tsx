import { useWidget } from './widgetContext.ts'
import type { WidgetNode } from '../shared/widgetPage.ts'
import { lazy, Suspense } from 'react'
import slots from 'virtual:flint-slots'
import { TableScroll } from './TableScroll.tsx'
import { InfiniteScroll, Link, router, usePage } from '@inertiajs/react'
import { Fragment, type ComponentType, type ReactNode, createContext, useContext, useEffect, useLayoutEffect, useMemo, useRef, useState, useSyncExternalStore } from 'react'

import type { ListProps, ListRecord } from '../shared/contracts.ts'
import { feedbackWithin } from '../shared/feedback.ts'
import { createViewReporter } from '../shared/history.ts'
import { rowActionIcons } from '../shared/icons.ts'
import { recordActionControls, type ActionControl } from '../shared/recordActions.ts'
const ActionDialog = lazy(async () => ({ default: (await import('./ActionDialog.tsx')).ActionDialog }))
import { ExportControls } from './ExportControls.tsx'
const ImportDialog = lazy(async () => ({ default: (await import('./ImportDialog.tsx')).ImportDialog }))
import { createFormURL, display, formQuerySuffix, recordChanges, rowActionGroups, rowActionTrigger } from '../shared/list.ts'
import { createResourceList, updateCommandKey, type ListCommand, type ResourceListController, type ResourceListRow } from '../shared/resourceList.ts'
import { isDialogBackdrop, viewedRecord, loadDetail, resolvedDetail, type DetailResult, recordDetailProps, recordDetailSlot, recordAttachmentsURL, loadRecordAttachments, loadRecordFileSizes, type RecordAttachments, type RecordDetailProps } from '../shared/recordDetail.ts'
import { localized, localizedTitle, recordCount } from '../shared/locale.ts'
import { ListFilters as FilterForm, ListFiltersButton } from './ListFilters.tsx'
import { openResourceForm, recordTitle, restoreListFocus } from '../shared/presentation.ts'
import { rememberRecord } from '../shared/recordNavigation.ts'
import { gridScope } from '../shared/gridViews.ts'
import { GridControls } from './GridControls.tsx'
import { RepeaterPreview } from './Repeater.tsx'
import { DetailLayout } from './DetailLayout.tsx'
import { IndexCell } from './IndexCell.tsx'
import { RecordDetailFields } from './RecordDetailFields.tsx'
import { RecordLanguage } from './RecordLanguage.tsx'
import { recordLanguagesView } from '../shared/recordLanguages.ts'
import { BatchEditor } from './BatchEditor.tsx'
import { batchEditRowLabel } from '../shared/batchEditor.ts'
import '../shared/list.css'
import { ActiveFilters } from './ActiveFilters.tsx'
import '../shared/presentation.css'
import { Icon } from './Icon.tsx'
import { useLocale } from './locale.ts'
import { ImagePreview, type PreviewImage } from './ImagePreview.tsx'
import { ListSearch as SearchForm } from './ListSearch.tsx'
import { RowActions } from './RowActions.tsx'
import { Shell } from './Shell.tsx'
import { resourceInspection, type Inspection } from '../shared/inspector.ts'
import { InlineInspection } from './Inspector.tsx'
import { ResourceInspector } from './ResourceInspector.tsx'
import { SlotOutlet } from './SlotOutlet.tsx'
import { DataGrid } from '../datagrid/react/DataGrid.tsx'
import { Pager } from '../datagrid/react/Pager.tsx'

type Store = ReturnType<typeof createResourceList>
interface ListContext {
  props: ListProps
  store: Store
  snapshot: ReturnType<Store['getSnapshot']>
  viewedID?: string
  content: ReturnType<typeof recordLanguagesView>
  previewImage: (label: string, fullSize?: string) => { label: string, open(src: string, alt: string): void }
  moreTools: boolean
  setMoreTools: (update: boolean | ((open: boolean) => boolean)) => void
  view: (row: ListRecord) => void
}

const Context = createContext<ListContext | null>(null)

function useListContext() {
  const value = useContext(Context)
  if (!value) throw new Error('Resource list components require a ResourceListPage ancestor.')
  return value
}

export function useResourceList(): ResourceListController {
  return useListContext().snapshot.list
}

export function IndexPage({ children, ...props }: ListProps & { children?: ReactNode }) {
  return <ResourceListView key={gridScope(props)} page={props}>{children}</ResourceListView>
}

type ListOverride = ComponentType<{ widget: WidgetNode, children?: ReactNode }>
export function ResourceList({ children, header, override, ...props }: ListProps & {
  children?: ReactNode, header?: ReactNode, override?: ListOverride
}) {
  return <ResourceListView key={gridScope(props)} page={props} embedded header={header} override={override}>{children}</ResourceListView>
}

function ResourceListView({ page: props, children, embedded, header, override: Override }: {
  page: ListProps, children?: ReactNode, embedded?: boolean, header?: ReactNode, override?: ListOverride
}) {
  const widget = useWidget()
  const Heading = embedded ? 'h2' : 'h1'
  const detailID = 'flint-list-record-title' + (widget ? '-' + widget.node.key : '')
  const { resource, total } = props
  const formSuffix = formQuerySuffix(props)
  useEffect(() => restoreListFocus(resource), [resource])
  const detailFields = resource.fields.filter(field => field.read && !field.hideOnDetail)
  const { language, t } = useLocale()
  const [contentLocale, selectLocale] = useState('')
  const content = useMemo(() => recordLanguagesView(resource.fields, contentLocale, language), [resource.fields, contentLocale, language])
  const inspection = resourceInspection(usePage().flash?.flintInspector as Inspection | undefined, resource.key, language, t)
  const title = localizedTitle(language, widget?.node.title ? widget.node : resource)
  const latestView = useRef(view)
  useLayoutEffect(() => { latestView.current = view })
  const [store] = useState(() => createResourceList(props, router, language, row => latestView.current(row), widget))
  const snapshot = useSyncExternalStore(store.subscribe, store.getSnapshot)
  useLayoutEffect(store.mount, [store])
  useLayoutEffect(() => store.sync(props, language), [store, props, language])
  const { actions, collection, setImportTrigger } = store
  const { state: { busy, actionForm }, collectionState, collectionDialog, editingCells, importTrigger, catalog } = snapshot
  const [moreTools, setMoreTools] = useState(false)
  const [viewedID, setViewedID] = useState<string>()
  const [reportView] = useState(createViewReporter)
  const detailSource = viewedRecord(props, viewedID)
  const [detailResult, setDetailResult] = useState<DetailResult>()
  const [detailAttempt, setDetailAttempt] = useState(0)
  const viewed = resolvedDetail(detailSource, detailResult)
  const shownRecord = content.detail(viewed)
  useLayoutEffect(() => {
    setDetailResult(undefined)
    if (!detailSource?.detailUrl) return
    const request = new AbortController()
    void loadDetail(detailSource, request.signal).then(data => {
      if (!request.signal.aborted) setDetailResult(data)
    })
    return () => request.abort()
  }, [detailSource, detailAttempt])
  const dialog = useRef<HTMLDialogElement>(null)
  const backdrop = useRef(false)
  const Detail = slots[recordDetailSlot(resource.key)] as ComponentType<RecordDetailProps> | undefined
  const [fileSizes, setFileSizes] = useState<{ row: ListRecord, sizes: Record<string, number> }>()
  useEffect(() => {
    if (Detail || !viewed?.fileInfo) return
    const request = new AbortController()
    void loadRecordFileSizes(viewed, request.signal, resource.fields).then(sizes => {
      if (!request.signal.aborted) setFileSizes({ row: viewed, sizes })
    })
    return () => request.abort()
  }, [Detail, viewed, resource.fields])
  const [attachments, setAttachments] = useState<{ row: ListRecord; data: RecordAttachments } | null>(null)
  const attachmentsLink = viewed && !Detail && props.detailAttachments ? recordAttachmentsURL(resource.collectionUrl ?? resource.url, viewed.id) : ''
  useEffect(() => {
    setAttachments(null)
    if (!attachmentsLink || !viewed) return
    const request = new AbortController()
    void loadRecordAttachments(attachmentsLink, request.signal).then(result => {
      if (!request.signal.aborted) setAttachments({ row: viewed, data: result })
    })
    return () => request.abort()
  }, [attachmentsLink, viewed])
  const gallery = attachments?.row === viewed && attachments.data.link === attachmentsLink ? attachments.data : null
  const imageDialog = useRef<HTMLDialogElement>(null)
  const [image, setImage] = useState<PreviewImage | null>(null)
  function openImage(src: string, alt: string) {
    setImage({ src, alt })
    imageDialog.current?.showModal()
  }
  function previewImage(label: string, fullSize?: string) {
    return { label: t('Open image: {name}', { name: label }), open: (src: string, alt: string) => openImage(fullSize || src, alt) }
  }

  useEffect(() => { if (props.openRecord) view(props.openRecord) }, [props.openRecord?.id])
  useLayoutEffect(() => {
    if (viewed || !detailSource) reportView(viewed)
  }, [detailSource?.id, viewed?.id])
  useLayoutEffect(() => {
    if (detailSource && dialog.current) return feedbackWithin(dialog.current)
    dialog.current?.close()
  }, [detailSource?.id])
  function view(row: ListRecord) {
    void rememberRecord(props, props.resource.key, row.id)
    setDetailResult(undefined)
    if (row.detailUrl) setDetailAttempt(attempt => attempt + 1)
    setViewedID(row.id)
    dialog.current?.showModal()
  }
  const rowClickMode = resource.presentation?.rowClick

  const context = { props, store, snapshot, content, previewImage, moreTools, setMoreTools, view, viewedID }
  const body = <>
        <header className="flint-heading">
          <div className="flint-list-title">
            <Heading tabIndex={resource.presentation?.tooltip ? 0 : -1} data-flint-tooltip={resource.presentation?.tooltip && t(resource.presentation.tooltip)} data-flint-list-heading="">{title}</Heading>
            {total >= 0 && <span className="flint-list-total" title={recordCount(language, total)}>{total.toLocaleString(language)}</span>}
            <RecordLanguage locales={content.locales} value={content.current} onChange={selectLocale} disabled={editingCells > 0} />
            {inspection?.header && <ResourceInspector report={inspection} position="header" />}
          </div>
          {header}
          {children === undefined && <ListHeaderActions />}
        </header>
        <SlotOutlet entries={props.slots?.['resource.index.before']} props={{ ...props, resource }} />
        <section className="flint-panel flint-list" data-compact-actions={resource.compactActions || undefined} aria-label={title}>
          {snapshot.pendingRefresh && <span className="flint-widget-pending" role="status">{t('Changes available')}</span>}
          {(snapshot.requiredFilters.length > 0 || snapshot.scopeHint) && <div className="flint-widget-scope">
            {snapshot.requiredFilters.length > 0 && <div className="flint-widget-required">
              {snapshot.requiredFilters.map(({ key, label, value }) =>
                <span key={key}><Icon name="lock" /><span>{label}: <strong>{value}</strong></span></span>)}
            </div>}
            {snapshot.scopeHint && <p className="flint-field-hint">{snapshot.scopeHint}</p>}
          </div>}
          <ListFeedback />
          {Override && widget ? <Override widget={widget.node}><DefaultList /></Override>
            : children === undefined ? <DefaultList /> : children}
          {inspection?.footer && <ResourceInspector report={inspection} position="footer" />}
        </section>
        <SlotOutlet entries={props.slots?.['resource.index.after']} props={{ ...props, resource }} />
        <dialog ref={dialog} data-surface={resource.presentation?.view || (rowClickMode === 'drawer' ? 'drawer' : undefined)} data-size={resource.presentation?.viewLayout?.size} className="flint-list-dialog flint-record-detail" aria-labelledby={detailID}
          onPointerDown={event => { backdrop.current = event.button === 0 && isDialogBackdrop(event) }}
          onClick={event => {
            const dismiss = backdrop.current && isDialogBackdrop(event)
            backdrop.current = false
            if (dismiss) event.currentTarget.close()
          }} onClose={event => {
            // A close event can arrive after the same dialog has reopened.
            if (event.currentTarget.open) return
            backdrop.current = false
            setViewedID(undefined)
          }}>
          <header>
            <div>
              <p className="flint-record-detail-context">{title}{viewed && <span> #{viewed.id}</span>}</p>
              <h2 id={detailID}>{recordTitle(resource, shownRecord) ?? t('View record')}</h2>
              <RecordLanguage locales={content.locales} value={content.current} onChange={selectLocale} disabled={editingCells > 0} />
            </div>
            <button className="flint-list-action" type="button" aria-label={t('Close')} title={t('Close')}
                    onClick={() => dialog.current?.close()}><Icon name="close" /></button>
          </header>
          {detailSource && !viewed && (detailResult?.source !== detailSource
            ? <p role="status">{t('Loading…')}</p>
            : <div role="alert">
                <p>{t(detailResult.refresh ? 'Refresh the list before continuing.' : 'Could not load the record.')}</p>
                <button className="flint-button" type="button" onClick={() => {
                  if (detailResult.refresh) {
                    dialog.current?.close()
                    void actions.refresh(props, false)
                  } else setDetailAttempt(attempt => attempt + 1)
                }}>{t(detailResult.refresh ? 'Refresh list' : 'Retry')}</button>
              </div>)}
          {viewed && shownRecord && (Detail ? <Detail key={viewed.id} {...recordDetailProps(shownRecord, detailFields)} /> :
            <DetailLayout key={viewed.id} relationsUrl={viewed.relationsUrl} layout={resource.presentation?.viewLayout} fields={detailFields}
              historyUrl={viewed.historyUrl} refreshRecord={() => void actions.refresh(props, false)}>
              {group => <RecordDetailFields resource={resource} viewed={viewed} shownRecord={shownRecord}
                fields={group.fields} columns={group.columns} fileSizes={fileSizes?.row === viewed ? fileSizes.sizes : undefined}
                previewImage={previewImage} />}
            </DetailLayout>
          )}
          {!Detail && viewed?.repeaterUrl && <RepeaterPreview
            key={`repeaters-${viewed.id}:${viewed.revision}`} url={viewed.repeaterUrl} />}
          {attachmentsLink && <section className="flint-record-attachments" aria-label={t('Attachments')}>
            <h3>{t('Attachments')}</h3>
            {!gallery ? <p role="status">{t('Loading attachments…')}</p>
              : gallery.failed ? <p role="status">{t('Could not load attachments.')}</p>
              : gallery.items.length === 0 ? <p>{t('No media attachments.')}</p>
              : <ul>{gallery.items.map(item => <li key={item.id}>
                  {item.kind === 'video' ? <video src={item.url} controls playsInline preload="none" aria-label={item.label} />
                    : item.kind === 'file' ? <a href={item.url} download>{item.label}</a>
                    : item.openInNewTab === true ? <a href={item.url} target="_blank" rel="noopener"
                      aria-label={t('Open image: {name}', { name: item.label })}>
                      <img src={item.url} alt={item.label} loading="lazy" />
                    </a> : <button type="button" aria-haspopup="dialog" aria-label={t('Open image: {name}', { name: item.label })}
                      onClick={() => openImage(item.url, item.label)}>
                      <img src={item.url} alt={item.label} loading="lazy" />
                    </button>}
                  {item.kind !== 'file' && <span>{item.label}</span>}
                </li>)}</ul>}
          </section>}
          {viewed && <SlotOutlet entries={props.slots?.['resource.detail']} props={{ ...props, resource, record: viewed }} />}
          {viewed && (viewed.editUrl || !!viewed.recordActions?.length) && <footer className="flint-detail-actions">
            <ActionButtons controls={recordActionControls(catalog, viewed, language)} />
            {viewed.editUrl && <a className="flint-button" href={viewed.editUrl + formSuffix}
              onClick={event => openResourceForm(event.nativeEvent, router, props, language, viewed)}>
              <Icon name="pencil" />{t('Edit')}
            </a>}
          </footer>}
        </dialog>
        {importTrigger && props.importPreviewUrl && !!props.importFormats?.length &&
          <Suspense fallback={<span className="flint-sr-only" role="status">{t('Loading…')}</span>}><ImportDialog key={props.importPreviewUrl} trigger={importTrigger} applyUrl={props.importApplyUrl}
            close={refresh => { setImportTrigger(undefined); if (refresh) void actions.refresh(props, false) }}
            url={props.importPreviewUrl} queueUrl={props.importQueueUrl} formats={props.importFormats} maxBytes={props.importMaxBytes} /></Suspense>}
        {actionForm && <Suspense fallback={<span className="flint-sr-only" role="status">{t('Loading…')}</span>}><ActionDialog draft={actionForm} busy={busy} cancel={actions.cancelAction}
          change={actions.changeActionField} submit={() => void actions.submitAction(props)} /></Suspense>}
        {collectionState.draft && !collectionState.hidden && <Suspense fallback={<span role="status">{t('Loading…')}</span>}>
          <ActionDialog draft={collectionState.draft} busy={collectionDialog.locked} collection={collectionDialog}
            select={collection.select} cancel={collection.cancel} change={collection.change} submit={() => void store.submitCollection()} />
        </Suspense>}
        <ImagePreview dialog={imageDialog} image={image} onClose={() => setImage(null)} />
  </>
  return <Context.Provider value={context}>
    <InlineInspection.Provider value={!!inspection}>
      {embedded ? body : <Shell {...props} title={title} active={resource.url}>{body}</Shell>}
    </InlineInspection.Provider>
  </Context.Provider>
}

function DefaultList() {
  const { store, snapshot: { result: { filterFields, filterCount } }, moreTools } = useListContext()
  const [filtersOpen, setFiltersOpen] = useState(false)
  return <>
    <div className="flint-list-toolbar" data-tools-open={moreTools || undefined}>
      {!store.widget?.node.disabledTools?.includes('search') && <ListSearch />}
      {!store.widget?.node.disabledTools?.includes('filters') && filterFields.length > 0 && <ListFiltersButton open={filtersOpen} count={filterCount}
        onToggle={() => setFiltersOpen(open => !open)} />}
      <ListViews />
      <ListTools />
    </div>
    {!store.widget?.node.disabledTools?.includes('filters') && <ListFilters open={filtersOpen} />}
    <ListBulkActions />
    <ListResults><ListTable /></ListResults>
    <ListPagination />
  </>
}

export function ListHeaderActions() {
  const { props, snapshot: { collectionControls } } = useListContext()
  const { resource } = props
  const { language, t } = useLocale()
  const formSuffix = formQuerySuffix(props)
  const headerActionSlots = props.slots?.['resource.header.actions']
  const collectionActionButtons = collectionControls.map(({ action, control, command }) =>
    <button key={action.key} type="button" className={'flint-button ' + (action.danger ? 'flint-button-danger' : 'flint-button-secondary')}
      data-collection-action={action.plan || action.selection ? action.key : undefined}
      aria-haspopup={action.plan || action.selection ? 'dialog' : undefined}
      disabled={command.disabled} title={command.reason} data-flint-tooltip={action.tooltip && t(action.tooltip)}
      onClick={event => command.run(event.currentTarget)}>
      {control.icon && <Icon name={control.icon} />}{control.label}
    </button>)
  const headingPrimaryAction = props.titleAction?.url ? (
    <a className="flint-button" href={props.titleAction.url} data-flint-tooltip={props.titleAction.tooltip && t(props.titleAction.tooltip)}><Icon name="plus" />{localized(language, props.titleAction.label, props.titleAction.labels)}</a>
  ) : props.titleAction ? (
    <p className="flint-list-title-hint" tabIndex={props.titleAction.tooltip ? 0 : undefined} data-flint-tooltip={props.titleAction.tooltip && t(props.titleAction.tooltip)}>{localized(language, props.titleAction.label, props.titleAction.labels)}</p>
  ) : resource.canCreate ? (
    <a className="flint-button" href={createFormURL(resource, formSuffix)} data-flint-form-trigger="" data-flint-create=""
      onClick={event => openResourceForm(event.nativeEvent, router, props, language)}><Icon name="plus" />{t('New record')}</a>
  ) : null
  if (!headerActionSlots?.length && !collectionActionButtons.length) return headingPrimaryAction
  return <div className="flint-heading-actions">
    {headerActionSlots?.length ? <SlotOutlet entries={headerActionSlots} props={{ ...props, resource }} /> : null}
    {collectionActionButtons}
    {headingPrimaryAction}
  </div>
}

export function ListSearch() {
  const { snapshot: { result: { searchField, searchValue }, state, list } } = useListContext()
  const { language } = useLocale()
  return searchField ? <SearchForm key={searchField.key + ':' + searchValue} value={searchValue} busy={state.busy}
    onSearch={list.search} label={localized(language, searchField.label, searchField.labels)} /> : null
}

export function ListFilters({ open = true }: { open?: boolean }) {
  const { props, store, snapshot: { result, state: { busy }, list, exportBusy, editingCells } } = useListContext()
  const { filterLinks, showFilterStrip, activeFilters, filterFields, filterCount, searchField, searchValue } = result
  return <>
    {filterLinks && <nav className="flint-filter-links" aria-label={filterLinks.label} inert={exportBusy || editingCells > 0}>
      {filterLinks.items.map(item => store.widget
        ? <button type="button" key={item.value} aria-current={item.active ? 'page' : undefined} onClick={() => store.navigate(item.url)}>{item.label}</button>
        : <Link key={item.value} href={item.url}
        aria-current={item.active ? 'page' : undefined}>{item.label}</Link>)}
    </nav>}
    {showFilterStrip && <ActiveFilters activeFilters={activeFilters} filtersOpen={open}
      busy={list.busy} onReset={list.clearFilters} onRemove={store.removeFilter} />}
    {filterFields.length > 0 && <FilterForm fields={filterFields} values={props.filters ?? {}} count={filterCount}
      open={open} busy={busy} onSubmit={event => { event.preventDefault(); store.filter(new FormData(event.currentTarget)) }}
      onReset={list.clearFilters}>
      {searchField && <input type="hidden" name={'filter.' + searchField.key} value={searchValue} />}
    </FilterForm>}
  </>
}

export function ListViews() {
  const { store, snapshot } = useListContext()
  const { gridColumns, layoutState } = snapshot
  return gridColumns.length ? <GridControls grid={store.grid} state={layoutState} columns={gridColumns}
    busy={snapshot.exportBusy || !!snapshot.exportState.ids} /> : null
}

export function ListTools() {
  const { props, store: { widget, setBatchSelection, setImportTrigger }, snapshot, moreTools, setMoreTools } = useListContext()
  const { list, blocked, navigating, editingCells, batchSelection, selected, gridColumns, layoutState,
    exportState, exportKey, exporter, exportBusy } = snapshot
  const { t } = useLocale()
  return <>
    <button className="flint-button flint-button-secondary flint-list-tool" type="button" disabled={list.busy}
            aria-label={t('Refresh')} title={t('Refresh')} onClick={() => void list.refresh()}>
      <Icon name="refresh" /><span>{t('Refresh')}</span>
    </button>
    <button type="button" className="flint-button flint-button-secondary flint-list-more" aria-expanded={moreTools}
      title={t('More tools')} aria-label={t('More tools')} onClick={() => setMoreTools(open => !open)}>
      <Icon name="more" />
    </button>
    {props.batchEdit && !batchSelection && !exportState.ids && (
      <button
        className="flint-button flint-button-secondary"
        type="button"
        disabled={blocked || navigating || editingCells > 0}
        data-batch-toggle="" data-list-extra={widget ? '' : undefined} aria-label={t('Batch edit')} title={t('Batch edit')}
        onClick={() => setBatchSelection(selected.map(row => row.id))}
      >
        <Icon name="pencil" /><span className="flint-tool-text">{t('Batch edit')}</span>
      </button>
    )}
    {props.importPreviewUrl && !!props.importFormats?.length &&
      <button type="button" className="flint-button flint-button-secondary" aria-haspopup="dialog"
        data-list-extra="" disabled={exportBusy} onClick={event => { setMoreTools(true); setImportTrigger(event.currentTarget) }}>
        <Icon name="upload" />{t('Import')}
      </button>}
    {exportKey && <ExportControls key={exportKey} list={props} exporter={exporter} revealTools={() => setMoreTools(true)}
      state={exportState} busy={exportBusy} columns={gridColumns} layout={layoutState.layout} />}
  </>
}

function ListFeedback() {
  const { props, snapshot: { state: { message, error, conflict }, collectionState, list } } = useListContext()
  const { language, t } = useLocale()
  const changes = recordChanges(props.resource, conflict)
  return <>
    {collectionState.phase === 'refreshFailed' && <span className="flint-action-retry">
      <span role="alert">{t('Action completed. Could not refresh the list.')}</span>
      <button type="button" className="flint-button flint-button-secondary" onClick={() => void list.refresh()}>{t('Refresh list')}</button>
    </span>}
    {message && <p className="flint-list-message" data-error={error || undefined}>{t(message)}</p>}
    {conflict && changes.length > 0 && (
      <section className="flint-conflict flint-list-conflict" aria-labelledby="flint-list-conflict-title">
        <h2 id="flint-list-conflict-title">{t('Record changed')}</h2>
        <TableScroll>
          <table className="flint-table">
            <thead>
              <tr>
                <th scope="col">{t('Field')}</th>
                <th scope="col">{t('Previous value')}</th>
                <th scope="col">{t('Current value')}</th>
              </tr>
            </thead>
            <tbody>
              {changes.map(field => (
                <tr key={field.key}>
                  <th scope="row">{localized(language, field.label, field.labels)}</th>
                  <td>{display(conflict.before.values[field.key], language, field.currency)}</td>
                  <td>{display(conflict.current.values[field.key], language, field.currency)}</td>
                </tr>
              ))}
            </tbody>
          </table>
        </TableScroll>
      </section>
    )}
  </>
}

function ActionButtons({ controls, commands, menu = false }: {
  controls: ActionControl[], commands?: readonly ListCommand[], menu?: boolean
}) {
  const { snapshot } = useListContext()
  const { t } = useLocale()
  return controls.map(control => {
    const command = commands ? commands.find(item => item.key === control.action.key) : snapshot.actionCommand(control)
    const style = menu ? 'flint-list-action' + (control.action.danger ? ' flint-list-action-danger' : '')
      : 'flint-button ' + (control.action.danger ? 'flint-button-danger' : 'flint-button-secondary')
    return <button key={control.action.key} type="button" className={'flint-record-action ' + style}
      disabled={!command || command.disabled} title={control.disabled} aria-label={control.label}
      data-flint-tooltip={!control.disabled && control.action.tooltip ? t(control.action.tooltip) : undefined}
      aria-description={control.disabled} aria-haspopup={control.confirm || control.action.form ? 'dialog' : undefined}
      onClick={event => command?.run(rowActionTrigger(event.currentTarget))}>
      {control.icon && <Icon name={control.icon} />}
      <span>{control.label}{control.disabled && <small>{control.disabled}</small>}</span>
    </button>
  })
}

export function ListBulkActions() {
  const { language, t } = useLocale()
  const { props, snapshot: { batchSelection, exportState, selected, list, catalog } } = useListContext()
  if (batchSelection || exportState.ids || !selected.length) return null
  const controls = recordActionControls(catalog, selected, language)
  const commands = list.bulkActions.slice(controls.length)
  const batch = commands.find(item => item.key === 'builtin:batchEdit')
  return <div className="flint-list-bulk" role="group" aria-label={t('Selected records')}>
    <strong aria-live="polite">{t('Selected: {count}', { count: selected.length })}</strong>
    <div className="flint-bulk-actions">
      {commands.filter(item => item !== batch).map(item => {
        const tip = props.bulkUpdates?.find(update => updateCommandKey(update) === item.key)?.tooltip
        return <button key={item.key} className={'flint-button ' + (item.key === 'builtin:forceDelete' ? 'flint-button-danger' : 'flint-button-secondary')}
          type="button" disabled={item.disabled} title={item.reason} data-flint-tooltip={tip ? t(tip) : undefined}
          onClick={event => item.run(event.currentTarget)}>{item.label}</button>
      })}
      <ActionButtons controls={controls} commands={list.bulkActions} />
      {batch && <button className="flint-button flint-button-secondary" type="button" disabled={batch.disabled}
        data-batch-open-selected="" onClick={event => batch.run(event.currentTarget)}>
        <Icon name="pencil" />{batch.label}
      </button>}
    </div>
    <button className="flint-button flint-button-secondary" type="button" disabled={list.busy}
      onClick={list.selection.clear}>{t('Clear selection')}</button>
  </div>
}

export function ListCell({ row: input, field: key, readOnly }: { row: ResourceListRow, field: string, readOnly?: boolean }) {
  const { props, snapshot, store, content, previewImage } = useListContext()
  const { language } = useLocale()
  const cell = snapshot.cell(input, key)
  if (!cell) return null
  const { row, field } = cell
  return <IndexCell row={row} field={field} label={localized(language, field.label, field.labels)} value={content.display(row, key)}
    secondary={!!readOnly || content.secondary(key)} blocked={snapshot.blocked} choices={props.inlineChoices?.[key]}
    trackEditor={store.trackEditor} previewImage={previewImage} />
}

export function ListRowSelect({ row }: { row: ResourceListRow }) {
  const { snapshot, store } = useListContext()
  const { t } = useLocale()
  if (!snapshot.record(row) || !snapshot.checks.page.has(row.id)) return null
  return <label className="flint-list-pick"><input className="flint-list-select" type="checkbox"
    aria-label={t('Select record {id}', { id: row.id })} disabled={!snapshot.list.selection.canSelect(row)}
    checked={snapshot.checks.checked.has(row.id)} onChange={event => store.changeCheck(event.currentTarget, row.id)} /></label>
}

export function ListRowActions({ row: input }: { row: ResourceListRow }) {
  const { props, snapshot, viewedID, view } = useListContext()
  const { resource } = props
  const { catalog, canOpenDetail } = snapshot
  const commandsForRow = snapshot.list.rowActions(input)
  const builtins = new Map(commandsForRow.map(command => [command.key, command]))
  const { language, t } = useLocale()
  const formSuffix = formQuerySuffix(props)
  const row = snapshot.record(input)
  if (!row) return null
  return <div className="flint-list-actions" data-viewing={viewedID === row.id || undefined}>
    {rowActionGroups(resource, row, canOpenDetail,
      recordActionControls(catalog, row, language)).map(({ overflow, actions: kinds, commands }) => {
      const buttons = kinds.map(kind => {
        const command = builtins.get('builtin:' + kind)!
        const label = command.label
        const help = resource.presentation?.rowActionTooltips?.[kind]
        const content = <><Icon name={rowActionIcons[kind]} />{overflow && label}</>
        if (kind === 'edit' && row.editUrl) return <a key={kind} className="flint-list-action" href={row.editUrl + formSuffix}
          data-flint-form-trigger={row.id} onClick={event => openResourceForm(event.nativeEvent, router, props, language, row)}
          aria-label={label} title={help ? undefined : label} data-flint-tooltip={help && t(help)}>{content}</a>
        if (kind === 'view' && row.viewUrl) return <Link key={kind} className="flint-list-action" href={row.viewUrl + formSuffix}
          aria-label={label} title={help ? undefined : label} data-flint-tooltip={help && t(help)}>{content}</Link>
        return <button key={kind} className={'flint-list-action' + (kind === 'delete' || kind === 'forceDelete' ? ' flint-list-action-danger' : '')}
          type="button" aria-label={label} title={help ? undefined : label} data-flint-tooltip={help && t(help)} disabled={kind !== 'view' && command.disabled}
          onClick={event => {
            if (kind === 'view') view(row)
            else command.run(rowActionTrigger(event.currentTarget))
          }}>{content}</button>
      })
      return overflow ? <RowActions key="overflow" label={t('Row actions')}>
        <ActionButtons controls={commands} commands={commandsForRow} menu />
        {row.rowActions?.map(action => <button key={action.url} type="button" className="flint-list-action" data-flint-tooltip={action.tooltip && t(action.tooltip)}
          disabled={builtins.get(updateCommandKey(action))?.disabled} onClick={event => builtins.get(updateCommandKey(action))?.run(event.currentTarget)}>
          {localized(language, action.label, action.labels)}
        </button>)}
        {buttons}
      </RowActions>
        : <Fragment key="inline"><ActionButtons controls={commands} commands={commandsForRow} />{buttons}</Fragment>
    })}
    {row.duplicateUrl && <a className="flint-list-action" href={row.duplicateUrl}
      aria-label={t('Create from record')} title={t('Create from record')}><Icon name="plus" /></a>}
  </div>
}

export function ListTable() {
  const { props, store, snapshot } = useListContext()
  const { grid, changeCheck } = store
  const { gridColumns, layoutState, handleRowClick, result: { rows, empty }, state: { busy }, navigating,
    exportState, exportBusy, blocked, checks } = snapshot
  const { t } = useLocale()
  return <DataGrid columns={gridColumns} layout={layoutState.layout} onLayoutChange={grid.update}
    summaries={props.summaries}
    summaryFields={props.resource.presentation?.grid?.summaryFields} translate={t}
    narrowMode={layoutState.narrowMode} onNarrowModeChange={grid.setNarrowMode}
    resizeLabel={column => t('Resize {name}', { name: column.label })}
    sort={props.sort} onSort={store.sort}
    onRowClick={handleRowClick}
    rows={rows} busy={busy || navigating} emptyLabel={empty.label} actionsLabel={t('Actions')}
    renderCell={(row, column) => <ListCell row={row} field={column.key} />}
    renderLeadingHeader={() => <label className="flint-list-pick"><input className="flint-list-select" type="checkbox"
      aria-label={t(props.gridScroll ? 'Select all loaded records' : 'Select all on this page')}
      disabled={exportState.ids ? exportBusy : blocked} checked={checks.all}
      ref={node => { if (node) node.indeterminate = checks.some }} onChange={event => changeCheck(event.currentTarget)} /></label>}
    renderLeadingCell={checks.page.size ? row => <ListRowSelect row={row} /> : undefined}
    renderActions={row => <ListRowActions row={row} />}
  />
}

function LoadMore({ fetch, hasMore, loading }: { fetch: () => void, hasMore: boolean, loading: boolean }) {
  const { store, snapshot } = useListContext()
  const { t } = useLocale()
  useLayoutEffect(() => { store.setLoadMore(hasMore ? fetch : undefined, loading) }, [store, fetch, hasMore, loading])
  useLayoutEffect(() => () => store.setLoadMore(), [store])
  return hasMore && <div className="flint-pagination">
    <button type="button" className="flint-button flint-button-secondary" disabled={snapshot.list.busy || loading}
      onClick={() => snapshot.list.pager.loadMore?.()}>{t('Load more')}</button>
  </div>
}

function WidgetLoadMore() {
  const { props, store, snapshot: { list } } = useListContext()
  const { t } = useLocale()
  const button = useRef<HTMLButtonElement>(null)
  useLayoutEffect(() => {
    if (button.current && props.gridAutoLoad && !list.busy) return store.widget?.observeMore(button.current)
  }, [store, props.gridAutoLoad, props.gridPager?.next, list.busy])
  return props.gridPager?.next && <div className="flint-pagination">
    <button ref={button} className="flint-button flint-button-secondary" type="button" disabled={list.busy}
      onClick={list.pager.loadMore}>{t('Load more')}</button>
  </div>
}

export function ListResults({ children }: { children?: ReactNode }) {
  const { props, store: { actions, setBatchSelection }, snapshot: { batchSelection, result: { rows, empty }, state, navigating } } = useListContext()
  const { resource } = props
  if (batchSelection) return <BatchEditor
    edit={props.batchEdit}
    rows={rows}
    selectedIds={batchSelection}
    rowLabel={row => recordTitle(resource, row as ListRecord) || batchEditRowLabel(row)}
    onRefresh={() => actions.refresh(props, false)}
    onClose={() => setBatchSelection(undefined)}
  />
  const results = rows.length ? children : <div className="datagrid-scroll" aria-busy={state.busy || navigating}>
    <p className="datagrid-empty" role="status">{empty.label}</p>
  </div>
  return <>
    {empty.icon && <div className="flint-list-empty-icon"><Icon name={empty.icon} /></div>}
    {props.gridScroll ? <InfiniteScroll data="gridScroll" manual={!props.gridAutoLoad} onlyNext preserveUrl
      next={({ fetch, hasMore, loading }) => <LoadMore fetch={fetch} hasMore={hasMore} loading={loading} />}>
      <div>{results}</div>
    </InfiniteScroll> : results}
    {props.gridAutoLoad !== undefined && !props.gridScroll && <WidgetLoadMore />}
    {empty.hint && <p className="flint-list-empty-hint">{empty.hint}</p>}
  </>
}

export function ListPagination() {
  const { props, store, snapshot: { pager, state: { busy } } } = useListContext()
  const { total, pageSize } = props
  const { language, t } = useLocale()
  return <div className="flint-list-footer">
    {total >= 0 && <span className="flint-count">{recordCount(language, total)}</span>}
    {pager && <Pager pager={pager} pageSize={pageSize}
      label={t('Pagination')} previousLabel={t(props.gridPager?.refresh && total >= 0 ? 'Back to results' : 'Previous')} nextLabel={t('Next')}
      sizeLabel={t('Rows per page')} restartLabel={t('First page')} busy={busy}
      onNavigate={store.navigate} />}
  </div>
}
