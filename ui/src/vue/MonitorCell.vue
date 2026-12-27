<script setup lang="ts">
import { Link, router } from '@inertiajs/vue3'
import { computed } from 'vue'
import { cellLabel, monitorTime, removeWake, runMonitorAction, type MonitorCell } from '../shared/monitor.ts'
import { useLocale } from './locale.ts'

const props = defineProps<{ cell: MonitorCell }>()
const { t, locale } = useLocale()
const label = computed(() => cellLabel(props.cell, t))
</script>

<template>
  <button v-if="cell.remove" type="button" class="flint-button flint-button-secondary" @click="removeWake(cell, t, () => router.reload())">{{ label }}</button>
  <button v-else-if="cell.action" type="button" class="flint-button flint-button-secondary" @click="runMonitorAction(cell, t, () => router.reload())">{{ label }}</button>
  <Link v-else-if="cell.url" :href="cell.url">{{ label }}</Link>
  <template v-else-if="cell.time">{{ label ? label + ': ' : '' }}<time :datetime="cell.time" :title="cell.time">{{ monitorTime(cell.time, true, locale.language) }}</time></template>
  <span v-else :class="{ 'flint-monitor-status': cell.tone }" :data-tone="cell.tone">{{ label || '–' }}</span>
  <small v-if="cell.note && !cell.history?.length" class="flint-monitor-note">{{ cellLabel(cell.note, t) }}</small>
  <details v-if="cell.history?.length" class="flint-monitor-history">
    <summary class="flint-monitor-note">{{ cell.note ? cellLabel(cell.note, t) : t('Attempt history') }}</summary>
    <ul>
      <li v-for="(item, idx) in cell.history" :key="`${item.attempt}-${idx}`">
        <strong>#{{ item.attempt }}</strong>
        <template v-if="item.failedAt"> · <time :datetime="item.failedAt" :title="item.failedAt">{{ monitorTime(item.failedAt, true, locale.language) }}</time></template>
        <template v-if="item.error"> — {{ item.error }}</template>
      </li>
    </ul>
  </details>
</template>
