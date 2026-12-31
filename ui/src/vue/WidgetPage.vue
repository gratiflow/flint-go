<script setup lang="ts">
import type { WidgetPageProps } from './widgetContext.ts'
import WidgetContent from './WidgetContent.vue'

const props = defineProps<WidgetPageProps>()
</script>

<template>
  <WidgetContent :key="JSON.stringify(widgetPage)" v-bind="props" />
</template>
