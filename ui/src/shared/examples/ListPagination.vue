<script setup lang="ts">
import { ListPagination, ListResults, ListTable } from '@gratiflow/flint-vue'
</script>

<!-- Render this layout inside ResourceListPage. -->
<template>
  <ListResults><ListTable /></ListResults>
  <ListPagination />
</template>
