<script setup lang="ts">
import { computed, defineAsyncComponent, onScopeDispose, shallowRef, watchEffect } from 'vue'

import { collectionDialog, createCollectionActionButton, type CollectionActionButtonProps } from '../shared/collectionActionButton.ts'
import { collectionActionControl } from '../shared/recordActions.ts'
import Icon from './Icon.vue'
import { useLocale } from './locale.ts'

const ActionDialog = defineAsyncComponent(() => import('./ActionDialog.vue'))
const props = defineProps<CollectionActionButtonProps>()
const { locale, t } = useLocale()
const actions = createCollectionActionButton()
const state = shallowRef(actions.getState())
onScopeDispose(actions.subscribe(() => { state.value = actions.getState() }))
watchEffect(() => {
  if (state.value.draft) actions.sync(props)
})
const control = computed(() => props.action?.url && collectionActionControl(props.action, locale.value.language))
const dialog = computed(() => collectionDialog(state.value, props, locale.value.language))
</script>

<template>
  <template v-if="control">
    <span v-if="state.phase === 'refreshFailed'" class="flint-action-retry">
      <span role="alert">{{ t('Action completed. Could not refresh the list.') }}</span>
      <button type="button" class="flint-button flint-button-secondary" @click="actions.refresh(props)">{{ t('Refresh list') }}</button>
    </span>
    <button v-else type="button" :data-collection-action="control.action.key" aria-haspopup="dialog"
      class="flint-button" :class="control.action.danger ? 'flint-button-danger' : 'flint-button-secondary'"
      :disabled="disabled || state.phase === 'refreshing'" :data-flint-tooltip="control.action.tooltip && t(control.action.tooltip)"
      @click="actions.begin(props, $event.currentTarget as HTMLElement)">
      <Icon v-if="control.icon" :name="control.icon" />{{ control.label }}
    </button>
    <ActionDialog v-if="state.draft && !state.hidden" :draft="state.draft" :busy="dialog.locked" :collection="dialog"
      :focus-fallback="focusFallback" @select="actions.select" @cancel="actions.cancel" @change="actions.change" @submit="actions.submit(props)" />
  </template>
</template>
