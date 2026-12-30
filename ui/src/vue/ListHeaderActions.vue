<script setup lang="ts">
import Icon from './Icon.vue'
import ListTitleAction from './ListTitleAction.vue'
import ShellSlots from './ShellSlots.vue'
import { useLocale } from './locale.ts'
import { useListContext } from './resourceList.ts'

const { t } = useLocale()
const { props, snapshot } = useListContext()
</script>

<template>
  <div v-if="props.slots?.['resource.header.actions']?.length || snapshot.collectionControls.length" class="flint-heading-actions">
    <ShellSlots v-if="props.slots?.['resource.header.actions']?.length" :entries="props.slots['resource.header.actions']" :props="{ ...props }" />
    <button v-for="{ action, control, command } in snapshot.collectionControls" :key="action.key" type="button"
      :data-collection-action="action.plan || action.selection ? action.key : undefined"
      :aria-haspopup="action.plan || action.selection ? 'dialog' : undefined"
      :class="['flint-button', control.action.danger ? 'flint-button-danger' : 'flint-button-secondary']"
      :disabled="command.disabled" :title="command.reason" :data-flint-tooltip="control.action.tooltip && t(control.action.tooltip)"
      @click="command.run($event.currentTarget as HTMLElement)">
      <Icon v-if="control.icon" :name="control.icon" />{{ control.label }}
    </button>
    <ListTitleAction />
  </div>
  <ListTitleAction v-else />
</template>
