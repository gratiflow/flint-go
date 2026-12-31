<script setup lang="ts">
import { h } from 'vue'
import { WidgetPage, type WidgetPageProps } from '@gratiflow/flint-vue'

// In a custom page, use the props from flint.Page instead of this offline fixture.
const props: WidgetPageProps = {
  page: { title: 'Dispatch' }, data: null,
  widgetPage: { id: 'preview', scope: 'preview', widgets: [
    { key: 'delivery', kind: 'group', title: 'Delivery', span: 12 },
  ] },
}
const Summary = () => h('p', 'Two parcels are ready for pickup.')
</script>

<template>
  <WidgetPage v-bind="props" :overrides="{ delivery: Summary }" />
</template>
