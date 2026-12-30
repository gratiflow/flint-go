<script setup lang="ts">
import GridControls from './GridControls.vue'
import { useListContext } from './resourceList.ts'

const { store, snapshot } = useListContext()
</script>

<template>
  <GridControls v-if="snapshot.columns.length" :grid="store.grid" :state="snapshot.layoutState" :columns="snapshot.gridColumns"
    :busy="snapshot.exportBusy || !!snapshot.exportState.ids" />
</template>
