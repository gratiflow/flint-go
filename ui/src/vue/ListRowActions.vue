<script setup lang="ts">
import { Link, router } from '@inertiajs/vue3'
import { computed } from 'vue'

import type { RowAction } from '../shared/contracts.ts'
import { rowActionIcons } from '../shared/icons.ts'
import { formQuerySuffix, rowActionGroups, rowActionTrigger } from '../shared/list.ts'
import { openResourceForm } from '../shared/presentation.ts'
import { recordActionControls, type ActionControl } from '../shared/recordActions.ts'
import { updateCommandKey, type ResourceListRow } from '../shared/resourceList.ts'
import ActionButtons from './ActionButtons.vue'
import Icon from './Icon.vue'
import RowActions from './RowActions.vue'
import { useLocale } from './locale.ts'
import { useListContext } from './resourceList.ts'

const input = defineProps<{ row: ResourceListRow }>()
const { locale, t } = useLocale()
const { props, list, snapshot, viewedID, view } = useListContext()
const row = computed(() => snapshot.value.record(input.row))
const resource = computed(() => props.resource)
const formSuffix = computed(() => formQuerySuffix(props))
const commands = computed(() => list.rowActions(input.row))
const builtins = computed(() => new Map(commands.value.map(command => [command.key, command])))
const blocked = computed(() => snapshot.value.locked)

function startAction(control: ActionControl, trigger: HTMLElement) {
  commands.value.find(command => command.key === control.action.key)?.run(trigger)
}

function activate(kind: RowAction, event: MouseEvent) {
  const record = row.value
  if (!record) return
  if (kind === 'edit') return openResourceForm(event, router, props, locale.value.language, record)
  if (kind === 'view') {
    if (!record.viewUrl) view(record)
    return
  }
  builtins.value.get('builtin:' + kind)?.run(rowActionTrigger(event.currentTarget as HTMLElement))
}
</script>

<template>
  <div v-if="row" class="flint-list-actions" :data-viewing="viewedID === row.id || undefined">
    <component v-for="group in rowActionGroups(resource, row, snapshot.canOpenDetail,
      recordActionControls(snapshot.catalog, row, locale.language))" :key="String(group.overflow)"
      :is="group.overflow ? RowActions : 'span'" v-bind="group.overflow ? { label: t('Row actions') } : { class: 'flint-inline-actions' }">
      <ActionButtons :menu="group.overflow" :controls="group.commands" :blocked="blocked" @start="startAction" />
      <template v-if="group.overflow">
        <button v-for="action in row.rowActions" :key="action.url" :data-flint-tooltip="action.tooltip && t(action.tooltip)" type="button" class="flint-list-action"
          :disabled="blocked" @click="builtins.get(updateCommandKey(action))?.run($event.currentTarget as HTMLElement)">
          {{ builtins.get(updateCommandKey(action))?.label }}
        </button>
      </template>
      <component v-for="kind in group.actions" :key="kind" :is="kind === 'edit' ? 'a' : kind === 'view' && row.viewUrl ? Link : 'button'"
        class="flint-list-action" :class="{ 'flint-list-action-danger': kind === 'delete' || kind === 'forceDelete' }"
        v-bind="kind === 'edit' && row.editUrl ? { href: row.editUrl + formSuffix, 'data-flint-form-trigger': row.id }
          : kind === 'view' && row.viewUrl ? { href: row.viewUrl + formSuffix }
          : { type: 'button', disabled: kind !== 'view' && blocked }"
        :aria-label="builtins.get('builtin:' + kind)?.label" :title="resource.presentation?.rowActionTooltips?.[kind] ? undefined : builtins.get('builtin:' + kind)?.label"
        :data-flint-tooltip="resource.presentation?.rowActionTooltips?.[kind] ? t(resource.presentation.rowActionTooltips[kind]!) : undefined"
        @click="activate(kind, $event)">
        <Icon :name="rowActionIcons[kind]" />
        <template v-if="group.overflow">{{ builtins.get('builtin:' + kind)?.label }}</template>
      </component>
    </component>
    <a v-if="row.duplicateUrl" class="flint-list-action" :href="row.duplicateUrl"
       :aria-label="t('Create from record')" :title="t('Create from record')"><Icon name="plus" /></a>
  </div>
</template>
