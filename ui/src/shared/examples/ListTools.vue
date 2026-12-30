<script setup lang="ts">
import { ListResults, ListTable, ListTools } from '@gratiflow/flint-vue'
</script>

<!-- Render this layout inside ResourceListPage. -->
<template>
  <header><ListTools /></header>
  <ListResults><ListTable /></ListResults>
</template>
