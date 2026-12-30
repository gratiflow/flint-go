<script setup lang="ts">
import { ListResults, ListSearch, ListTable } from '@gratiflow/flint-vue'
</script>

<!-- Render this layout inside ResourceListPage. -->
<template>
  <header><ListSearch /></header>
  <ListResults><ListTable /></ListResults>
</template>
