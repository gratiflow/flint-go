<script setup lang="ts">
import { computed } from 'vue'

import { display, recordChanges } from '../shared/list.ts'
import { localized } from '../shared/locale.ts'
import TableScroll from './TableScroll.vue'
import { useLocale } from './locale.ts'
import { useListContext } from './resourceList.ts'

const { locale, t } = useLocale()
const { props, store, snapshot } = useListContext()
const state = computed(() => snapshot.value.state)
const changes = computed(() => recordChanges(props.resource, state.value.conflict))
</script>

<template>
  <span v-if="snapshot.collectionState.phase === 'refreshFailed'" class="flint-action-retry">
    <span role="alert">{{ t('Action completed. Could not refresh the list.') }}</span>
    <button type="button" class="flint-button flint-button-secondary" @click="store.retryCollection()">{{ t('Refresh list') }}</button>
  </span>
  <p v-if="state.message" class="flint-list-message" :data-error="state.error || undefined">{{ t(state.message) }}</p>
  <section v-if="state.conflict && changes.length" class="flint-conflict flint-list-conflict" aria-labelledby="flint-list-conflict-title">
    <h2 id="flint-list-conflict-title">{{ t('Record changed') }}</h2>
    <TableScroll>
      <table class="flint-table">
        <thead>
          <tr>
            <th scope="col">{{ t('Field') }}</th>
            <th scope="col">{{ t('Previous value') }}</th>
            <th scope="col">{{ t('Current value') }}</th>
          </tr>
        </thead>
        <tbody>
          <tr v-for="field in changes" :key="field.key">
            <th scope="row">{{ localized(locale.language, field.label, field.labels) }}</th>
            <td>{{ display(state.conflict.before.values[field.key], locale.language, field.currency) }}</td>
            <td>{{ display(state.conflict.current.values[field.key], locale.language, field.currency) }}</td>
          </tr>
        </tbody>
      </table>
    </TableScroll>
  </section>
</template>
