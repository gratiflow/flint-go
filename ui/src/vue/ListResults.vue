<script setup lang="ts">
import { InfiniteScroll } from '@inertiajs/vue3'
import { computed } from 'vue'

import { batchEditRowLabel } from '../shared/batchEditor.ts'
import type { ListRecord } from '../shared/contracts.ts'
import { recordTitle } from '../shared/presentation.ts'
import BatchEditor from './BatchEditor.vue'
import Icon from './Icon.vue'
import ListLoadMore from './ListLoadMore.vue'
import { useListContext } from './resourceList.ts'

const { props, store, snapshot } = useListContext()
const result = computed(() => snapshot.value.result)
</script>

<template>
  <BatchEditor v-if="snapshot.batchSelection"
    :edit="props.batchEdit"
    :rows="result.rows"
    :selected-ids="snapshot.batchSelection"
    :row-label="row => recordTitle(props.resource, row as ListRecord) || batchEditRowLabel(row)"
    :on-refresh="() => store.actions.refresh(props, false)"
    :on-close="() => store.setBatchSelection()"
  />
  <template v-else>
    <div v-if="result.empty.icon" class="flint-list-empty-icon"><Icon :name="result.empty.icon" /></div>
    <InfiniteScroll v-if="props.gridScroll" data="gridScroll" :manual="!props.gridAutoLoad" only-next preserve-url>
      <!-- Inertia remembers direct child changes on a timer. Keep this child
           mounted while the app switches layouts or appends a page. -->
      <div>
        <slot v-if="result.rows.length" />
        <div v-else class="datagrid-scroll" :aria-busy="snapshot.state.busy || snapshot.navigating">
          <p class="datagrid-empty" role="status">{{ result.empty.label }}</p>
        </div>
      </div>
      <template #next="{ fetch, hasMore, loading }">
        <ListLoadMore :fetch="fetch" :has-more="hasMore" :loading="loading" />
      </template>
    </InfiniteScroll>
    <slot v-else-if="result.rows.length" />
    <div v-else class="datagrid-scroll" :aria-busy="snapshot.state.busy || snapshot.navigating">
      <p class="datagrid-empty" role="status">{{ result.empty.label }}</p>
    </div>
    <p v-if="result.empty.hint" class="flint-list-empty-hint">{{ result.empty.hint }}</p>
  </template>
</template>
