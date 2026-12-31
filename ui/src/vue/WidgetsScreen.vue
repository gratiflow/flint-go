<script setup lang="ts">
import { pageShell } from '../shared/page.ts'
import type { WidgetPageProps } from './widgetContext.ts'
import Shell from './Shell.vue'
import WidgetPage from './WidgetPage.vue'

const props = defineProps<WidgetPageProps>()
</script>

<template>
  <Shell v-bind="pageShell(props)">
    <WidgetPage v-bind="props" />
  </Shell>
</template>
