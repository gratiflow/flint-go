<script setup lang="ts">
import { onScopeDispose, watch } from 'vue'

import { useLocale } from './locale.ts'
import { useListContext } from './resourceList.ts'

const props = defineProps<{ fetch: () => void, loading: boolean, hasMore: boolean }>()
const { t } = useLocale()
const { store, list } = useListContext()
const load = () => props.fetch()
watch([() => props.hasMore, () => props.loading], () => {
  store.setLoadMore(props.hasMore ? load : undefined, props.loading)
}, { immediate: true })
onScopeDispose(() => store.setLoadMore())
</script>

<template>
  <div v-if="hasMore" class="flint-pagination">
    <button type="button" class="flint-button flint-button-secondary" :disabled="list.busy || !list.pager.loadMore"
      @click="list.pager.loadMore?.()">{{ t('Load more') }}</button>
  </div>
</template>
