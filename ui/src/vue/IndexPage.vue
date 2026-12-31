<script setup lang="ts">
import type { ListProps } from '../shared/contracts.ts'
import { gridScope } from '../shared/gridViews.ts'
import ResourceListView from './ResourceListView.vue'

const props = defineProps<ListProps>()
</script>

<template>
  <ResourceListView standalone :key="gridScope(props)" v-bind="props">
    <template v-if="$slots.default" #default><slot /></template>
  </ResourceListView>
</template>
