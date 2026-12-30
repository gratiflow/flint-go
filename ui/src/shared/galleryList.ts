import type { Router } from '@inertiajs/core'
import type { ListProps } from './contracts.ts'

// The gallery has no resource endpoint. Keep all data local and omit Workspace,
// record navigation, writable fields and attachment URLs from the preview.
const path = '/__flint-gallery-preview__/products'
const field = { kind: 'text', read: true, create: false, update: false, nullable: false, required: false, filter: false }

export function galleryList(query = new URLSearchParams()): ListProps {
  const search = query.get('filter.search') ?? ''
  const category = query.get('filter.category') ?? ''
  const filtered = [
    { id: '1', product: 'Desk lamp', category: 'Lighting' },
    { id: '2', product: 'Reading chair', category: 'Furniture' },
    { id: '3', product: 'Floor lamp', category: 'Lighting' },
  ].filter(row => row.product.toLowerCase().includes(search.toLowerCase()) && (!category || row.category === category))
  const page = query.get('page') === '2' && filtered.length > 2 ? 2 : 1
  const link = (page: string) => {
    const params = new URLSearchParams(query)
    params.set('page', page)
    return path + '?' + params
  }
  return {
    resource: {
      key: 'gallery-products', title: 'Products', url: path, canCreate: false,
      fields: [
        { ...field, key: 'product', label: 'Product' },
        { ...field, key: 'category', label: 'Category' },
      ],
      filters: [
        { key: 'search', label: 'Search products', kind: 'search' },
        { key: 'category', label: 'Category', kind: 'select',
          choices: ['Furniture', 'Lighting'].map(value => ({ value, label: value })) },
      ],
    },
    titleAction: { label: 'Preview only' },
    filters: { ...(search && { search }), ...(category && { category }) },
    rows: filtered.slice((page - 1) * 2, page * 2).map(({ id, product, category }) => ({
      id, revision: '1', values: { product, category },
      recordActions: [{ key: 'archive', url: path, disabled: 'Archiving is disabled in this preview' }],
    })),
    recordActions: [{ key: 'archive', label: 'Archive', bulkUrl: path }],
    page, total: filtered.length, pageSize: 2,
    gridPager: { next: page === 1 && filtered.length > 2 ? link('2') : undefined, previous: page === 2 ? link('1') : undefined },
  }
}

export function previewListVisits(router: Pick<Router, 'on'>, name: string, update: (page: ListProps) => void) {
  if (!['ListSearch', 'ListFilters', 'ListPagination', 'ListTools'].includes(name)) return
  const source = new URL(window.location.href)
  return router.on('before', ({ detail: { visit } }) => {
    const { url } = visit
    if (url.origin !== source.origin) return
    if (url.pathname === path) {
      if (visit.method === 'get') update(galleryList(url.searchParams))
      return false
    }
    // The toolbar reloads the current document URL. Demonstrate a failed
    // refresh without sending a request from the offline gallery.
    if (name === 'ListTools' && visit.method === 'get' && visit.headers['X-Flint-Refresh'] === '1' &&
      url.pathname === source.pathname && url.search === source.search) return false
  })
}
