<script setup lang="ts">
import { ListHeaderActions, ListResults, ListTable } from '@gratiflow/flint-vue'
</script>

<!-- Render this layout inside ResourceListPage. -->
<template>
  <header><ListHeaderActions /></header>
  <ListResults><ListTable /></ListResults>
</template>
