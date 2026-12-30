<script setup lang="ts">
import { computed } from 'vue'

import { localized } from '../shared/locale.ts'
import type { ResourceListRow } from '../shared/resourceList.ts'
import IndexCell from './IndexCell.vue'
import { useLocale } from './locale.ts'
import { useListContext } from './resourceList.ts'

const input = defineProps<{ row: ResourceListRow, field: string, readOnly?: boolean }>()
const { locale } = useLocale()
const { snapshot, props, store, content, previewImage } = useListContext()
const cell = computed(() => snapshot.value.cell(input.row, input.field))
</script>

<template>
  <IndexCell v-if="cell" :row="cell.row" :field="cell.field" :label="localized(locale.language, cell.field.label, cell.field.labels)"
    :value="content.display(cell.row, field)" :secondary="readOnly || content.secondary(field)"
    :blocked="snapshot.blocked" :choices="props.inlineChoices?.[field]"
    :track-editor="store.trackEditor" :preview-image="previewImage" />
</template>
