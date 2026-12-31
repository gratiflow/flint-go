<script setup lang="ts">
import { pageShell } from '../shared/page.ts'
import type { WidgetPageProps } from './widgetContext.ts'
import { useLocale } from './locale.ts'
import Shell from './Shell.vue'
import WidgetPage from './WidgetPage.vue'

const props = defineProps<WidgetPageProps>()
const { locale } = useLocale()
</script>

<template>
  <Shell v-bind="pageShell(props, locale.language)">
    <WidgetPage v-bind="props" />
  </Shell>
</template>
