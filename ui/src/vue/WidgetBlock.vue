<script setup lang="ts">
import { computed, onMounted, onScopeDispose, provide, shallowRef, useTemplateRef, type Component } from 'vue'
import type { WidgetNode, WidgetRuntime } from '../shared/widgetPage.ts'
import { localizedTitle } from '../shared/locale.ts'
import type { ShellProps } from '../shared/contracts.ts'
import CollectionActionButton from './CollectionActionButton.vue'
import DashboardWidgets from './DashboardWidgets.vue'
import ResourceList from './ResourceListView.vue'
import StandaloneGridPage from './StandaloneGridPage.vue'
import { useLocale } from './locale.ts'
import { Contents, WidgetContext } from './widgetContext.ts'

const props = defineProps<{ node: WidgetNode, runtime: WidgetRuntime, shell: ShellProps, overrides?: Record<string, Component> }>()
const { locale, t } = useLocale()
const title = computed(() => localizedTitle(locale.value.language, props.node))
const source = props.runtime.sources.get(props.node.key)!
provide(WidgetContext, source)
const root = useTemplateRef('root')
const state = shallowRef(source.getSnapshot())
onScopeDispose(source.subscribe(() => { state.value = source.getSnapshot() }))
let dispose: (() => void) | undefined
onMounted(() => { dispose = source.mount(root.value!) })
onScopeDispose(() => dispose?.())
const override = computed(() => props.overrides && Object.hasOwn(props.overrides, props.node.key) ? props.overrides[props.node.key] : undefined)
</script>

<template>
  <div ref="root" class="flint-widget-block" :data-flint-widget="node.key" :aria-busy="!!state.loading"
    :data-flint-stale="state.stale ? 'true' : undefined"
    :style="{ '--span': node.span || 12, '--columns': node.columns || 1 }">
    <div v-if="state.error" role="alert" class="flint-widget-retry">{{ title }} · {{ t('Unable to load widget.') }}
      <button type="button" class="flint-button flint-button-secondary" @click="source.retry">{{ t('Retry') }}</button>
    </div>
    <span v-if="state.loading && !state.list && !state.grid && !state.action && !state.widget" role="status">{{ t('Loading…') }}</span>
    <ResourceList v-if="state.list" v-bind="state.list" :override="override">
      <template #header>
        <WidgetBlock v-for="item in node.headerActions" :key="item.key" :node="item" :runtime="runtime" :shell="shell" :overrides="overrides" />
      </template>
    </ResourceList>
    <component v-else-if="node.kind !== 'resource-list'" :is="override || Contents" :widget="node">
      <template v-if="node.kind === 'group'">
        <h2 :data-flint-tooltip="node.tooltip && t(node.tooltip)">{{ title }}</h2>
        <div class="flint-widget-group">
          <WidgetBlock v-for="item in node.items" :key="item.key" :node="item" :runtime="runtime" :shell="shell" :overrides="overrides" />
        </div>
      </template>
      <StandaloneGridPage v-else-if="state.grid" :grid="state.grid" />
      <CollectionActionButton v-else-if="state.action" :action="state.action" :on-refresh="source.refresh" :on-committed="source.committed" />
      <DashboardWidgets v-else-if="state.widget" :widgets="[{ ...state.widget, span: 12 }]" :shell="{ ...shell, workspace: undefined }" />
    </component>
  </div>
</template>
