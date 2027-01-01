import { Link, router } from '@inertiajs/react'
import { useLayoutEffect, useRef, useState, useSyncExternalStore, type ComponentType, type CSSProperties, type ReactNode } from 'react'
import { pageBack, pageShell } from '../shared/page.ts'
import { localizedTitle } from '../shared/locale.ts'
import { widgetVisit, watchWidgetReturn } from '../shared/widgetVisit.ts'
import { createWidgetPage, type WidgetNode, type WidgetPageProps as BaseProps, type WidgetRuntime } from '../shared/widgetPage.ts'
import '../shared/widgetPage.css'
import { CollectionActionButton } from './CollectionActionButton.tsx'
import { DashboardWidgets } from './DashboardWidgets.tsx'
import { ResourceList } from './IndexPage.tsx'
import { useLocale } from './locale.ts'
import { Shell } from './Shell.tsx'
import { StandaloneGridPage } from './StandaloneGridPage.tsx'
import { WidgetContext, WidgetController } from './widgetContext.ts'

export interface WidgetPageProps<T = unknown> extends BaseProps<T> {
  overrides?: Record<string, ComponentType<{ widget: WidgetNode, children?: ReactNode }>>
}

export function WidgetsScreen(props: WidgetPageProps) {
  const { language } = useLocale()
  return <Shell {...pageShell(props, language)}><WidgetPage {...props} /></Shell>
}

export function WidgetPage(props: WidgetPageProps) {
  return <Content key={JSON.stringify(props.widgetPage)} {...props} />
}

function Content(props: WidgetPageProps) {
  const { page, widgetPage, onCommitted } = props
  const { language, t } = useLocale()
  const back = pageBack(props, page.back, language)
  const callback = useRef(onCommitted)
  useLayoutEffect(() => { callback.current = onCommitted })
  const [runtime, setRuntime] = useState<WidgetRuntime>()
  useLayoutEffect(() => {
    const visit = widgetVisit(router, widgetPage)
    setRuntime(createWidgetPage(widgetPage, pageShell(props), visit, () => callback.current))
    return watchWidgetReturn(router, visit)
  }, [])
  if (!runtime) return null
  return <WidgetController.Provider value={runtime.controller}>
    <header className="flint-heading">
      <h1 data-flint-tooltip={page.tooltip && t(page.tooltip)}>{localizedTitle(language, page)}</h1>
      <div className="flint-heading-actions">
        {back && <Link className="flint-button flint-button-secondary" href={back.url}>{back.label}</Link>}
        {widgetPage.headerActions?.map(node => <Block key={node.key} node={node} runtime={runtime} page={props} />)}
      </div>
    </header>
    <div className="flint-widget-page">
      {widgetPage.widgets.map(node => <Block key={node.key} node={node} runtime={runtime} page={props} />)}
    </div>
  </WidgetController.Provider>
}

function Block({ node, runtime, page }: { node: WidgetNode, runtime: WidgetRuntime, page: WidgetPageProps }) {
  const source = runtime.sources.get(node.key)!
  const root = useRef<HTMLDivElement>(null)
  const state = useSyncExternalStore(source.subscribe, source.getSnapshot)
  useLayoutEffect(() => source.mount(root.current!), [source])
  const { language, t } = useLocale()
  const title = localizedTitle(language, node)
  const Override = page.overrides && Object.hasOwn(page.overrides, node.key) ? page.overrides[node.key] : undefined
  const child = (item: WidgetNode) => <Block key={item.key} node={item} runtime={runtime} page={page} />
  const content = node.kind === 'group' ? <>
    <h2 data-flint-tooltip={node.tooltip && t(node.tooltip)}>{title}</h2>
    <div className="flint-widget-group">{node.items?.map(child)}</div>
  </> : state.grid ? <StandaloneGridPage grid={state.grid} />
    : state.action ? <CollectionActionButton action={state.action} onRefresh={source.refresh} onCommitted={source.committed} />
    : state.widget ? <DashboardWidgets widgets={[{ ...state.widget, span: 12 }]} shell={{ ...pageShell(page), workspace: undefined }} />
    : null
  return <WidgetContext.Provider value={source}>
    <div className="flint-widget-block" ref={root} data-flint-widget={node.key} aria-busy={!!state.loading}
      data-flint-stale={state.stale ? 'true' : undefined}
      style={{ '--span': node.span || 12, '--columns': node.columns || 1 } as CSSProperties}>
      {state.error && <div role="alert" className="flint-widget-retry">{title} · {t('Unable to load widget.')}
        <button type="button" className="flint-button flint-button-secondary" onClick={source.retry}>{t('Retry')}</button>
      </div>}
      {state.loading && !content && !state.list && <span role="status">{t('Loading…')}</span>}
      {state.list ? <ResourceList {...state.list} header={node.headerActions?.map(child)} override={Override} />
        : node.kind === 'resource-list' ? null : Override ? <Override widget={node}>{content}</Override> : content}
    </div>
  </WidgetContext.Provider>
}
