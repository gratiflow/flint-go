<script setup lang="ts">
import { WidgetPage, type WidgetCommit, type WidgetPageController, type WidgetPageProps } from '@gratiflow/flint-vue'
import ProcessingCards from '../ProcessingCards.vue'

const props = defineProps<WidgetPageProps>()

function refreshProcessing(event: WidgetCommit, page: WidgetPageController) {
  if (event.widgetKey === 'confirmed') return page.refresh('processing')
}
</script>

<template>
  <WidgetPage v-bind="props" :overrides="{ processing: ProcessingCards }" :on-committed="refreshProcessing" />
</template>
