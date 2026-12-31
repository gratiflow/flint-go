<script setup lang="ts">
import { useNotificationSummary } from '@gratiflow/flint-vue'

defineOptions({ inheritAttrs: false })
const inbox = useNotificationSummary()
</script>

<template>
  <a v-if="inbox" :href="inbox.url">Inbox · {{ inbox.unread }} unread</a>
</template>
