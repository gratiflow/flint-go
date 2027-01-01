<script setup lang="ts">
import { computed, ref, shallowRef, watch } from 'vue'
import { Link } from '@inertiajs/vue3'
import {
  Alert, Badge, Button, Drawer, PageHeader, Panel, Select, Tabs, notify, panelRequest,
  refreshNavigationBadges, refreshNotificationCenter, useLocale, type PageProps,
} from '@gratiflow/flint-vue'
import { createReviewQueue, reviewLabels, type Review } from '../reports'
import '../reports.css'

const props = defineProps<PageProps<Review[]>>()
const { locale } = useLocale()
const labels = computed(() => reviewLabels(locale.value.language))
const filter = ref<HTMLLabelElement>()
const queue = computed(() => createReviewQueue(props.data, {
  panelRequest, notify, refreshNavigationBadges, refreshNotificationCenter,
}))
const view = shallowRef(queue.value.state)
watch(queue, (current, _, cleanup) => {
  cleanup(current.listen(state => { view.value = state }))
}, { immediate: true })
const selected = computed(() => view.value.selected)
</script>

<template>
  <PageHeader :title="page.title">
    <label class="review-filter" ref="filter">{{ labels.filter }}
      <Select :model-value="view.filter" @update:model-value="queue.filter(String($event))">
        <option v-for="item in labels.filters" :key="item.key" :value="item.key">{{ item.label }}</option>
      </Select>
    </label>
  </PageHeader>
  <Alert v-if="!view.rows.length" tone="info">{{ data.length ? labels.noMatches : labels.empty }}</Alert>
  <Panel v-else :padded="false" class="review-queue">
    <table :aria-label="labels.queue">
      <thead><tr><th>{{ labels.review }}</th><th>{{ labels.author }}</th><th>{{ labels.publication }}</th></tr></thead>
      <tbody>
        <tr v-for="row in view.rows" :key="row.url">
          <th scope="row"><Link :href="row.url">{{ row.title }}</Link></th>
          <td>{{ row.author }}</td>
          <td><div class="review-actions">
            <Button variant="secondary" aria-haspopup="dialog" :aria-label="labels.preview + ' · ' + row.title"
              @click="queue.select(row)">{{ labels.preview }}</Button>
            <Button v-if="row.approveUrl" :disabled="view.pending" @click="queue.approve(row, labels)">{{ labels.approve }}</Button>
            <Badge v-else :tone="row.published ? 'success' : 'warning'">{{ row.published ? labels.published : labels.pending }}</Badge>
          </div></td>
        </tr>
      </tbody>
    </table>
  </Panel>
  <Drawer :open="!!selected" :title="selected?.title ?? ''" :focus-fallback="() => filter?.control" @close="queue.select()">
    <div v-if="selected" class="review-preview">
      <Tabs v-slot="{ item }" :key="selected.url" :items="labels.tabs" :label="selected.title">
        <p v-if="item.key === 'review'">{{ selected.body }}</p>
        <p v-else-if="item.key === 'author'">{{ selected.author }} · {{ selected.authorHandle }}</p>
        <a v-else-if="selected.fileUrl" :href="selected.fileUrl" download>{{ labels.download }}</a>
        <p v-else>{{ labels.noFiles }}</p>
      </Tabs>
    </div>
    <template v-if="selected" #actions>
      <Button v-if="selected.approveUrl" :disabled="view.pending" @click="queue.approve(selected, labels)">{{ labels.approve }}</Button>
      <Badge v-else :tone="selected.published ? 'success' : 'warning'">{{ selected.published ? labels.published : labels.pending }}</Badge>
    </template>
  </Drawer>
</template>
