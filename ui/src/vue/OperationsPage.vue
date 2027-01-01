<script setup lang="ts">
import { computed, shallowRef, watch } from 'vue'

import type { ShellProps } from '../shared/contracts.ts'
import { operationCounts, type Operation, type OperationPage } from '../shared/operations.ts'
import { createOperationsPage, operationView } from '../shared/operationView.ts'
import Icon from './Icon.vue'
import ImportDialog from './ImportDialog.vue'
import { useLocale } from './locale.ts'
import Shell from './Shell.vue'

const props = defineProps<ShellProps & { operations: OperationPage }>()
const { locale, t } = useLocale()
const controller = computed(() => createOperationsPage(props.operations, props.operationCenter))
const state = shallowRef(controller.value.getState())
const dialog = shallowRef<{ operation: Operation, trigger: HTMLButtonElement }>()
function closeDialog(refresh: boolean) {
  dialog.value = undefined
  if (refresh) controller.value.refresh()
}
watch(controller, (active, _, cleanup) => {
  state.value = active.getState()
  cleanup(active.subscribe(() => {
    state.value = active.getState()
    if (state.value.denied) dialog.value = undefined
  }))
  dialog.value = undefined
}, { immediate: true })
const summary = computed(() => state.value.denied ? undefined : controller.value.getSummary() ?? undefined)
const rows = computed(() => state.value.page.items.map(op => ({ op, view: operationView(op, locale.value.language, state.value.page.url) })))
</script>

<template>
  <Shell v-bind="props" :operation-center="state.denied ? undefined : props.operationCenter" :operations-summary="summary" :title="t('My operations')">
    <header class="flint-heading">
      <h1>{{ t('My operations') }}</h1>
      <button v-if="!state.denied" type="button" class="flint-button flint-button-secondary" :disabled="state.pending === 'writing'" @click="controller.refresh">
        <Icon name="refresh" />{{ t('Refresh') }}
      </button>
    </header>
    <p v-if="state.page.partial" role="status">{{ t('Some sources are unavailable. The list and counts are incomplete.') }}</p>
    <p v-if="!state.denied && (!state.pending || rows.length)">{{ operationCounts(state.page, locale.language) }}</p>
    <p v-if="state.uncertain" role="alert">{{ t('Could not confirm the action. Check the operation status.') }}</p>
    <p v-if="state.error" role="alert" class="flint-field-error">{{ t(state.error) }}</p>
    <ul v-if="rows.length" class="flint-panel flint-operations">
      <li v-for="{op, view} in rows" :key="op.id" :id="op.id" :data-operation-id="op.id" :data-status="op.status" :data-unread="op.unread">
        <div>
          <h2 :id="op.id + '-title'">{{ view.title }}</h2>
          <small><time :datetime="op.createdAt">{{ view.started }}</time></small>
          <small v-if="view.expires">{{ view.expires }}</small>
        </div>
        <div>
          <span class="flint-record-badge" role="status" :aria-label="view.title" :data-tone="view.tone">{{ view.status }}</span>
          <p v-if="view.progress">{{ view.progress }}</p>
          <progress v-if="view.showProgressBar" :max="op.total" :value="op.processed" :aria-label="view.title" />
          <small v-if="view.reason">{{ view.reason }}</small>
        </div>
        <div v-if="op.kind === 'external'" class="flint-actions">
          <a v-if="view.detailUrl" class="flint-button" :href="view.detailUrl" :aria-describedby="op.id + '-title'">
            {{ t('View details') }}
          </a>
          <button v-if="view.action" type="button" class="flint-button flint-button-secondary"
                  :aria-describedby="op.id + '-title'" :aria-disabled="!!state.pending"
                  @click="controller.runExternal(op)">{{ view.action }}</button>
        </div>
        <div v-else class="flint-actions">
          <a v-if="op.downloadUrl" class="flint-button" :href="op.downloadUrl">
            <Icon name="download" />{{ view.download }}
          </a>
          <button v-if="view.canOpen" type="button" class="flint-button" aria-haspopup="dialog"
                  @click="dialog = { operation: op, trigger: $event.currentTarget as HTMLButtonElement }">
            {{ t(op.previewUrl ? 'Review preview' : 'View report') }}
          </button>
          <button v-if="op.unread && op.readUrl" type="button" class="flint-button flint-button-secondary" :aria-disabled="!!state.pending"
                  @click="controller.markRead(op)">{{ t('Mark as read') }}</button>
          <button v-if="op.stopUrl" type="button" class="flint-button flint-button-secondary" :aria-disabled="!!state.pending"
                  @click="controller.stop(op)">{{ t('Stop batches') }}</button>
          <button v-if="op.dismissUrl" type="button" class="flint-button flint-button-secondary" :aria-disabled="!!state.pending"
                  @click="controller.dismiss(op)">{{ t('Remove from history') }}</button>
        </div>
      </li>
    </ul>
    <p v-else-if="!state.denied && !state.page.partial && !state.error" role="status">{{ t(state.pending ? 'Loading…' : 'No operations yet.') }}</p>
    <div v-if="state.previous || state.page.next" class="flint-actions">
      <button type="button" class="flint-button flint-button-secondary" :disabled="!!state.pending || !state.previous" @click="controller.previous">{{ t('Previous') }}</button>
      <button type="button" class="flint-button flint-button-secondary" :disabled="!!state.pending || !state.page.next" @click="controller.next">{{ t('Next') }}</button>
    </div>
    <ImportDialog v-if="dialog" v-bind="dialog" :formats="[]" :url="(dialog.operation.previewUrl ?? dialog.operation.reportUrl)!"
                  :apply-url="dialog.operation.applyUrl" @close="closeDialog" />
  </Shell>
</template>
