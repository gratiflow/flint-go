<script setup lang="ts">
import { ListResults, ListTable, ResourceList, type ResourceListProps } from '@gratiflow/flint-vue'

// Use the server's authorized list props in an application.
const list: ResourceListProps = {
  resource: { key: 'products', title: 'Products', url: '/products', canCreate: false,
    fields: [{ key: 'product', label: 'Product', kind: 'text', read: true, create: false, update: false, required: false, nullable: false, filter: false }] },
  rows: [{ id: '1', values: { product: 'Desk lamp' } }],
  page: 1, total: 1, pageSize: 10,
}
</script>

<template>
  <ResourceList v-bind="list">
    <ListResults><ListTable /></ListResults>
  </ResourceList>
</template>
