<script setup lang="ts">
import { ListCell, ListResults, ListRowActions, useResourceList } from '@gratiflow/flint-vue'

const list = useResourceList()
</script>

<!-- Render this layout inside ResourceListPage. -->
<template>
  <ListResults v-slot:default>
    <article v-for="row in list.rows" :key="row.id">
      <ListCell :row="row" field="product" read-only />
      <ListRowActions :row="row" />
    </article>
  </ListResults>
</template>
