<script setup lang="ts">
import { Button, ListResults, ListTable, ResourceListPage, type ResourceListProps } from '@gratiflow/flint-vue'

defineProps<{ list: ResourceListProps, onBack: () => void }>()
</script>

<template>
  <ResourceListPage v-bind="list">
    <Button @click="onBack">Back to gallery</Button>
    <slot><ListResults><ListTable /></ListResults></slot>
  </ResourceListPage>
</template>
