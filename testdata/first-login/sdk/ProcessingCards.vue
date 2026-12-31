<script setup lang="ts">
import { ListCell, ListPagination, ListResults, ListRowActions, ListSearch, useResourceList } from '@gratiflow/flint-vue'

const list = useResourceList()
</script>

<template>
  <ListSearch />
  <ListResults>
    <article v-for="row in list.rows" :key="row.id" :aria-label="'Ticket ' + row.id">
      <ListCell :row="row" field="name" />
      <ListRowActions :row="row" />
    </article>
  </ListResults>
  <ListPagination />
</template>
