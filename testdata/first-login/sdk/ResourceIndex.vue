<script setup lang="ts">
import { ResourceListPage, type ResourceListProps } from '@gratiflow/flint-vue'
import OrdersLayout from './OrdersLayout.vue'

const props = defineProps<ResourceListProps>()
</script>

<template>
  <ResourceListPage v-if="props.resource.key === 'desk-orders-vue'" v-bind="props">
    <OrdersLayout />
  </ResourceListPage>
  <ResourceListPage v-else v-bind="props" />
</template>
