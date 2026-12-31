<script setup lang="ts">
import { defineAsyncComponent, ref, watch } from 'vue'
import type { FormProps } from '../shared/contracts.ts'
import type { NestedEditor } from '../shared/editor.ts'
import type { RelationTab } from '../shared/relations.ts'

const RelationTable = defineAsyncComponent(() => import('./RelationTable.vue'))
const props = defineProps<{ tab: RelationTab, active: boolean, refresh: () => void }>()
// Only the edit page supplies an editor. Keep it out of read-only list and detail views.
defineSlots<{ editor?: (slot: { form: FormProps, nested: NestedEditor }) => unknown }>()
const visited = ref(props.active)
watch(() => props.active, active => { if (active) visited.value = true })
</script>

<template>
  <div class="flint-relation" role="tabpanel" :id="'related-panel-' + tab.key" :aria-labelledby="'related-tab-' + tab.key" :hidden="!active">
    <RelationTable v-if="visited" :tab="tab" :active="active" :editable="!!$slots.editor" :refresh="refresh">
      <template #editor="editor"><slot name="editor" v-bind="editor" /></template>
    </RelationTable>
  </div>
</template>
