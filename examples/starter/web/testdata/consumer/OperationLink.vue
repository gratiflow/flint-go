<script setup lang="ts">
import { useOperationSummary } from '@gratiflow/flint-vue'

defineOptions({ inheritAttrs: false })
const operations = useOperationSummary()
</script>

<template>
  <a v-if="operations" :href="operations.url">Jobs · {{ operations.active }} active · {{ operations.unread }} unread</a>
</template>
