<script setup lang="ts">
import ExportControls from './ExportControls.vue'
import Icon from './Icon.vue'
import { useLocale } from './locale.ts'
import { useListContext } from './resourceList.ts'

const { t } = useLocale()
const { props, snapshot, store, moreTools, list } = useListContext()
</script>

<template>
  <button class="flint-button flint-button-secondary flint-list-tool" type="button" :disabled="list.busy"
          :aria-label="t('Refresh')" :title="t('Refresh')" @click="list.refresh()">
    <Icon name="refresh" /><span>{{ t('Refresh') }}</span>
  </button>
  <button type="button" class="flint-button flint-button-secondary flint-list-more" :aria-expanded="moreTools"
    :title="t('More tools')" :aria-label="t('More tools')" @click="moreTools = !moreTools">
    <Icon name="more" />
  </button>
  <button
    v-if="props.batchEdit && !snapshot.batchSelection && !snapshot.exportState.ids"
    class="flint-button flint-button-secondary"
    type="button"
    :disabled="snapshot.blocked || snapshot.navigating || snapshot.editingCells > 0"
    data-batch-toggle="" :data-list-extra="store.widget ? '' : undefined" :aria-label="t('Batch edit')" :title="t('Batch edit')"
    @click="store.setBatchSelection(snapshot.selected.map(row => row.id))"
  >
    <Icon name="pencil" /><span class="flint-tool-text">{{ t('Batch edit') }}</span>
  </button>
  <button v-if="props.importPreviewUrl && props.importFormats?.length" type="button" class="flint-button flint-button-secondary"
          aria-haspopup="dialog" data-list-extra="" :disabled="snapshot.exportBusy" @click="moreTools = true; store.setImportTrigger($event.currentTarget as HTMLButtonElement)">
    <Icon name="upload" />{{ t('Import') }}
  </button>
  <ExportControls v-if="snapshot.exportKey" :key="snapshot.exportKey" :list="props" :exporter="snapshot.exporter" :reveal-tools="() => { moreTools = true }"
    :state="snapshot.exportState" :busy="snapshot.exportBusy" :columns="snapshot.gridColumns" :layout="snapshot.layoutState.layout" />
</template>
