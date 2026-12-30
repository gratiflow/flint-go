<script setup lang="ts">
import { Link } from '@inertiajs/vue3'
import { computed } from 'vue'

import ActiveFilters from './ActiveFilters.vue'
import ListFilters from './ListFilters.vue'
import { useListContext } from './resourceList.ts'

const { open = true } = defineProps<{ open?: boolean }>()
const { props, store, list, snapshot } = useListContext()
const result = computed(() => snapshot.value.result)
function filter(event: Event) {
  if (event.currentTarget instanceof HTMLFormElement) store.filter(new FormData(event.currentTarget))
}
</script>

<template>
  <nav v-if="result.filterLinks" class="flint-filter-links" :aria-label="result.filterLinks.label"
    :inert="snapshot.exportBusy || snapshot.editingCells > 0">
    <Link v-for="item in result.filterLinks.items" :key="item.value" :href="item.url"
      :aria-current="item.active ? 'page' : undefined">{{ item.label }}</Link>
  </nav>
  <ActiveFilters v-if="result.showFilterStrip" :active-filters="result.activeFilters" :filters-open="open"
    :busy="snapshot.state.busy || snapshot.navigating || snapshot.layoutState.busy" @remove="store.removeFilter" @reset="list.clearFilters" />
  <ListFilters v-if="result.filterFields.length" :fields="result.filterFields" :filters="props.filters" :count="result.filterCount"
    :open="open" :busy="snapshot.state.busy" @apply="filter" @reset="list.clearFilters">
    <input v-if="result.searchField" type="hidden" :name="'filter.' + result.searchField.key" :value="result.searchValue">
  </ListFilters>
</template>
