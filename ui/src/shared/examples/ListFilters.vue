<script setup lang="ts">
import { ListFilters, ListResults, ListTable } from '@gratiflow/flint-vue'
</script>

<!-- Render this layout inside ResourceListPage. -->
<template>
  <aside><ListFilters /></aside>
  <ListResults><ListTable /></ListResults>
</template>
