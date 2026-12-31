import { WidgetPage, type WidgetPageProps } from '@gratiflow/flint-react'

// In a custom page, use the props from flint.Page instead of this offline fixture.
const props: WidgetPageProps = {
  page: { title: 'Dispatch' }, data: null,
  widgetPage: { id: 'preview', scope: 'preview', widgets: [
    { key: 'delivery', kind: 'group', title: 'Delivery', span: 12 },
  ] },
}

function Summary() {
  return <p>Two parcels are ready for pickup.</p>
}

export default function Example() {
  return <WidgetPage {...props} overrides={{ delivery: Summary }} />
}
