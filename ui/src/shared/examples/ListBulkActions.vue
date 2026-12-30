<script setup lang="ts">
import { ListBulkActions, ListResults, ListTable } from '@gratiflow/flint-vue'
</script>

<!-- Render this layout inside ResourceListPage. -->
<template>
  <ListBulkActions />
  <ListResults><ListTable /></ListResults>
</template>
