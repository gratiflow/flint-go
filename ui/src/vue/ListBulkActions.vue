<script setup lang="ts">
import { computed } from 'vue'

import { recordActionControls, type ActionControl } from '../shared/recordActions.ts'
import { updateCommandKey } from '../shared/resourceList.ts'
import ActionButtons from './ActionButtons.vue'
import Icon from './Icon.vue'
import { useLocale } from './locale.ts'
import { useListContext } from './resourceList.ts'

const { locale, t } = useLocale()
const { props, snapshot, list } = useListContext()
const selected = computed(() => snapshot.value.selected)
const controls = computed(() => recordActionControls(snapshot.value.catalog, selected.value, locale.value.language))
const builtins = computed(() => list.bulkActions.slice(controls.value.length))
const batch = computed(() => builtins.value.find(item => item.key === 'builtin:batchEdit'))
const commands = computed(() => builtins.value.filter(command => command !== batch.value).map(command => {
  return { command, tooltip: props.bulkUpdates?.find(update => updateCommandKey(update) === command.key)?.tooltip }
}))
function startAction(control: ActionControl, trigger: HTMLElement) {
  list.bulkActions.find(item => item.key === control.action.key)?.run(trigger)
}
</script>

<template>
  <div v-if="!snapshot.batchSelection && !snapshot.exportState.ids && selected.length"
    class="flint-list-bulk" role="group" :aria-label="t('Selected records')">
    <strong aria-live="polite">{{ t('Selected: {count}', { count: selected.length }) }}</strong>
    <div class="flint-bulk-actions">
      <button v-for="{ command, tooltip } in commands" :key="command.key" class="flint-button"
        :class="command.key === 'builtin:forceDelete' ? 'flint-button-danger' : 'flint-button-secondary'"
        type="button" :disabled="command.disabled" :title="command.reason" :data-flint-tooltip="tooltip && t(tooltip)"
        @click="command.run($event.currentTarget as HTMLElement)">{{ command.label }}</button>
      <ActionButtons :controls="controls" :blocked="snapshot.locked" @start="startAction" />
      <button v-if="batch" class="flint-button flint-button-secondary" type="button" :disabled="batch.disabled"
        data-batch-open-selected="" @click="batch.run($event.currentTarget as HTMLElement)">
        <Icon name="pencil" />{{ batch.label }}
      </button>
    </div>
    <button class="flint-button flint-button-secondary" type="button" :disabled="list.busy"
      @click="list.selection.clear()">{{ t('Clear selection') }}</button>
  </div>
</template>
