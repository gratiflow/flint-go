<script setup lang="ts">
import { HistoryPanel, type HistoryLoader } from '@gratiflow/flint-vue'

// In the panel, omit load and pass the authorized row's historyUrl.
const load: HistoryLoader = async (_url, cursor) => {
  if (cursor) return { entries: [{
    id: '1', kind: 'record.created', actor: 'customer/7', source: 'api',
    createdAt: '2026-03-16T08:00:00Z', version: false,
  }] }
  return { next: 'older', entries: [{
    id: '2', kind: 'record.updated', actor: 'worker/router', source: 'queue',
    createdAt: '2026-03-16T09:00:00Z', version: false,
    changes: [{ key: 'queue', label: 'Queue', before: 'inbox', after: 'support' }],
  }] }
}
</script>

<template>
  <HistoryPanel url="/tickets/1/history" :load="load" />
</template>
