<script setup lang="ts">
import DataGrid from '../datagrid/vue/DataGrid.vue'
import ListCell from './ListCell.vue'
import ListRowActions from './ListRowActions.vue'
import ListRowSelect from './ListRowSelect.vue'
import { useLocale } from './locale.ts'
import { useListContext } from './resourceList.ts'

const { t } = useLocale()
const { props, snapshot, store } = useListContext()
</script>

<template>
  <DataGrid
    :columns="snapshot.gridColumns" :layout="snapshot.layoutState.layout" :on-layout-change="store.grid.update"
    :summaries="props.summaries"
    :summary-fields="props.resource.presentation?.grid?.summaryFields" :translate="t"
    :narrow-mode="snapshot.layoutState.narrowMode" :on-narrow-mode-change="store.grid.setNarrowMode"
    :resize-label="column => t('Resize {name}', { name: column.label })"
    :sort="props.sort" :on-sort="store.sort"
    :on-row-click="snapshot.handleRowClick"
    :rows="snapshot.result.rows" :busy="snapshot.state.busy || snapshot.navigating" :empty-label="snapshot.result.empty.label" :actions-label="t('Actions')">
    <template v-if="snapshot.checks.page.size" #leadingHeader>
      <label class="flint-list-pick"><input class="flint-list-select" type="checkbox" :aria-label="t(props.gridScroll ? 'Select all loaded records' : 'Select all on this page')"
        :disabled="snapshot.exportState.ids ? snapshot.exportBusy : snapshot.blocked" :checked="snapshot.checks.all" :indeterminate.prop="snapshot.checks.some"
        @change="store.changeCheck($event.target as HTMLInputElement)"></label>
    </template>
    <template v-if="snapshot.checks.page.size" #leadingCell="{ row }">
      <ListRowSelect :row="row" />
    </template>
    <template #cell="{ row, column }">
      <ListCell :row="row" :field="column.key" />
    </template>
    <template #actions="{ row }">
      <ListRowActions :row="row" />
    </template>
  </DataGrid>
</template>
