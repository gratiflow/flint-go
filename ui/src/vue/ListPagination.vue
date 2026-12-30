<script setup lang="ts">
import Pager from '../datagrid/vue/Pager.vue'
import { recordCount } from '../shared/locale.ts'
import { useLocale } from './locale.ts'
import { useListContext } from './resourceList.ts'

const { locale, t } = useLocale()
const { props, store, snapshot } = useListContext()
</script>

<template>
  <div class="flint-list-footer">
    <span v-if="props.total >= 0" class="flint-count">{{ recordCount(locale.language, props.total) }}</span>
    <Pager v-if="snapshot.pager" :pager="snapshot.pager" :page-size="props.pageSize" :busy="snapshot.state.busy"
      :label="t('Pagination')" :previous-label="t(props.gridPager?.refresh && props.total >= 0 ? 'Back to results' : 'Previous')" :next-label="t('Next')"
      :size-label="t('Rows per page')" :restart-label="t('First page')" :on-navigate="store.navigate" />
  </div>
</template>
