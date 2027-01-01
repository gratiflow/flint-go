<script setup lang="ts">
import TableScroll from './TableScroll.vue'
import { Link } from '@inertiajs/vue3'
import { computed, ref, watch } from 'vue'
import type { ShellProps } from '../shared/contracts.ts'
import {
  canStackMonitorRows, cellLabel, monitorLayoutKey, readMonitorLayout, saveMonitorLayout,
  type MonitorLayout, type MonitorScreen,
} from '../shared/monitor.ts'
import { useLocale } from './locale.ts'
import MonitorCell from './MonitorCell.vue'
import Shell from './Shell.vue'

const props = defineProps<ShellProps & { monitor: MonitorScreen }>()
const { t } = useLocale()
const title = computed(() => cellLabel(props.monitor.title, t))
const key = computed(() => monitorLayoutKey(props.workspace?.scope))
const layout = ref(readMonitorLayout(key.value))
watch(key, value => { layout.value = readMonitorLayout(value) })
function choose(mode: MonitorLayout) {
  layout.value = mode
  saveMonitorLayout(key.value, mode)
}
const tables = computed(() => [
  ...(props.monitor.snapshots ? [{ table: props.monitor.snapshots, id: 'flint-monitor-snapshots' }] : []),
  { table: props.monitor, id: 'flint-monitor-description' },
].map(item => ({ ...item, adaptive: canStackMonitorRows(item.table) })))
</script>

<template>
  <Shell v-bind="props" :title="title">
    <header class="flint-heading flint-monitor-heading">
      <h1>{{ title }}</h1>
      <div v-if="monitor.links?.length" class="flint-monitor-links">
        <Link v-for="link in monitor.links" :key="link.url" :href="link.url!" class="flint-button flint-button-secondary">{{ cellLabel(link, t) }}</Link>
      </div>
    </header>
    <ul v-if="monitor.highlights?.length" class="flint-monitor-highlights">
      <li v-for="(cell, i) in monitor.highlights" :key="i"><MonitorCell :cell="cell" /></li>
    </ul>
    <section v-for="{table, id, adaptive} in tables" :key="id" class="flint-panel flint-section flint-monitor" :aria-labelledby="id">
      <h2 :id="id">{{ t(table.description) }}</h2>
      <div v-if="adaptive" class="flint-monitor-layout" role="group" :aria-label="t('Table layout')">
        <button class="flint-button" :class="{ 'flint-button-secondary': layout !== 'adaptive' }" type="button" :aria-pressed="layout === 'adaptive'" @click="choose('adaptive')">{{ t('Adaptive') }}</button>
        <button class="flint-button" :class="{ 'flint-button-secondary': layout !== 'table' }" type="button" :aria-pressed="layout === 'table'" @click="choose('table')">{{ t('Table') }}</button>
      </div>
      <TableScroll v-if="table.rows.length">
        <table class="flint-table" role="table" :data-layout="adaptive ? layout : undefined">
          <thead role="rowgroup"><tr role="row"><th v-for="column in table.columns" :key="column" role="columnheader" scope="col" :data-actions="column === 'Actions' || undefined">{{ t(column) }}</th></tr></thead>
          <tbody role="rowgroup">
            <tr v-for="(row, i) in table.rows" :key="i" role="row">
              <td v-for="(cell, j) in row" :key="j" role="cell" :data-actions="table.columns[j] === 'Actions' || undefined">
                <span v-if="adaptive" class="flint-monitor-label" aria-hidden="true">{{ t(table.columns[j]) }}</span>
                <MonitorCell :cell="cell" />
              </td>
            </tr>
          </tbody>
        </table>
      </TableScroll>
      <p v-else>{{ table.empty && t(table.empty) }}</p>
    </section>
  </Shell>
</template>
