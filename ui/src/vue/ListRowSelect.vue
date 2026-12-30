<script setup lang="ts">
import type { ResourceListRow } from '../shared/resourceList.ts'
import { useLocale } from './locale.ts'
import { useListContext } from './resourceList.ts'

defineProps<{ row: ResourceListRow }>()
const { t } = useLocale()
const { snapshot, store } = useListContext()
</script>

<template>
  <label v-if="snapshot.record(row) && snapshot.checks.page.has(row.id)" class="flint-list-pick">
    <input class="flint-list-select" type="checkbox" :aria-label="t('Select record {id}', { id: row.id })"
      :disabled="!snapshot.list.selection.canSelect(row)" :checked="snapshot.checks.checked.has(row.id)"
      @change="store.changeCheck($event.target as HTMLInputElement, row.id)">
  </label>
</template>
