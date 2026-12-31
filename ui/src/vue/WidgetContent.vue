<script setup lang="ts">
import { Link, router } from '@inertiajs/vue3'
import { computed, onScopeDispose, provide } from 'vue'
import { pageBack, pageShell } from '../shared/page.ts'
import { localizedTitle } from '../shared/locale.ts'
import { widgetVisit, watchWidgetReturn } from '../shared/widgetVisit.ts'
import { createWidgetPage } from '../shared/widgetPage.ts'
import '../shared/widgetPage.css'
import { useLocale } from './locale.ts'
import { WidgetController, type WidgetPageProps } from './widgetContext.ts'
import WidgetBlock from './WidgetBlock.vue'

const props = defineProps<WidgetPageProps>()
const { locale, t } = useLocale()
const shell = pageShell(props)
const back = computed(() => pageBack(props, props.page.back, locale.value.language))
const visit = widgetVisit(router, props.widgetPage)
onScopeDispose(watchWidgetReturn(router, visit))
const runtime = createWidgetPage(props.widgetPage, shell, visit, () => props.onCommitted)
provide(WidgetController, runtime.controller)
</script>

<template>
  <header class="flint-heading">
    <h1 :data-flint-tooltip="page.tooltip && t(page.tooltip)">{{ localizedTitle(locale.language, page) }}</h1>
    <div class="flint-heading-actions">
      <Link v-if="back" class="flint-button flint-button-secondary" :href="back.url">{{ back.label }}</Link>
      <WidgetBlock v-for="node in widgetPage.headerActions" :key="node.key" :node="node" :runtime="runtime" :shell="shell" :overrides="overrides" />
    </div>
  </header>
  <div class="flint-widget-page">
    <WidgetBlock v-for="node in widgetPage.widgets" :key="node.key" :node="node" :runtime="runtime" :shell="shell" :overrides="overrides" />
  </div>
</template>
