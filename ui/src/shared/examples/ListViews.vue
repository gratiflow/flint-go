<script setup lang="ts">
import { ListResults, ListTable, ListViews } from '@gratiflow/flint-vue'
</script>

<!-- Render this layout inside ResourceListPage. -->
<template>
  <header><ListViews /></header>
  <ListResults><ListTable /></ListResults>
</template>
