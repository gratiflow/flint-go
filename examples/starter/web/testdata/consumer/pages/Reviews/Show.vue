<script setup lang="ts">
import { ref } from 'vue'
import { PageHeader, Panel, useDraftGuard, type PageProps } from '@gratiflow/flint-vue'
import type { Detail } from '../reports'
import '../reports.css'

defineProps<PageProps<Detail>>()
const note = ref('')
useDraftGuard(() => note.value.length > 0, { revision: () => note.value })
</script>

<template>
  <PageHeader :title="page.title" :back="page.back?.url ? { url: page.back.url, label: 'Back to reviews' } : undefined" />
  <Panel class="review-detail" :title="data.title">
    <p>{{ data.author }} · {{ data.published ? 'Published' : 'Pending' }}</p>
    <blockquote>{{ data.body }}</blockquote>
    <label>Moderator note<input v-model="note" /></label>
  </Panel>
</template>
