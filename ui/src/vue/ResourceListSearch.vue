<script setup lang="ts">
import { localized } from '../shared/locale.ts'
import ListSearch from './ListSearch.vue'
import { useLocale } from './locale.ts'
import { useListContext } from './resourceList.ts'

const { locale } = useLocale()
const { snapshot, list } = useListContext()
</script>

<template>
  <ListSearch v-if="snapshot.result.searchField" :key="snapshot.result.searchField.key + ':' + snapshot.result.searchValue"
    :value="snapshot.result.searchValue" :busy="snapshot.state.busy"
    :label="localized(locale.language, snapshot.result.searchField.label, snapshot.result.searchField.labels)"
    @search="list.search" />
</template>
