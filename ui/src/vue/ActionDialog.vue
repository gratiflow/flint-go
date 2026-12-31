<script setup lang="ts">
import slots from 'virtual:flint-slots'
import { actionTextTool } from '../shared/textTool.ts'
import { computed, onMounted, onScopeDispose, ref, useId, watch } from 'vue'

import type { CollectionDialog } from '../shared/collectionActionButton.ts'
import type { CollectionSelectionMode, EditorValue } from '../shared/contracts.ts'
import { focusInvalidEditorField } from '../shared/editor.ts'
import { openActionDialog } from '../shared/presentation.ts'
import { actionError, actionFields, actionFormBlocked, actionSummary, type ActionDraft } from '../shared/recordActions.ts'
import EditorField from './EditorField.vue'
import { useLocale } from './locale.ts'

const props = defineProps<{ draft: ActionDraft, busy: boolean, collection?: CollectionDialog, focusFallback?: () => HTMLElement | null }>()
const emit = defineEmits<{ cancel: [], submit: [], select: [mode: CollectionSelectionMode], change: [key: string, value: EditorValue] }>()
const { locale, t } = useLocale()
const dialog = ref<HTMLDialogElement>()
const form = ref<HTMLFormElement>()
const id = useId()
const summary = computed(() => actionSummary(props.draft))
const formError = computed(() => props.draft.resolution && actionError(props.draft.resolution, locale.value.language, props.draft))
let dispose: (() => void) | undefined
onMounted(() => { dispose = openActionDialog(dialog.value!, () => emit('cancel'), props.draft.trigger, props.focusFallback) })
onScopeDispose(() => dispose?.())
watch([() => props.draft.validation, () => props.busy], ([validation, busy]) => {
  if (validation && (!busy || props.collection) && form.value) focusInvalidEditorField(form.value)
}, { flush: 'post' })
watch(() => props.collection?.summary, summary => {
  if (summary) form.value?.querySelector<HTMLElement>('[data-collection-summary]')?.focus()
}, { flush: 'post' })
</script>

<template>
  <dialog ref="dialog" class="flint-editor-dialog flint-action-dialog" data-surface="modal" data-size="sm"
          :aria-labelledby="id">
    <div class="flint-edit">
      <header class="flint-heading"><h1 :id="id">{{ draft.control.title }}</h1></header>
      <form ref="form" class="flint-panel flint-form" @keydown.enter="collection && $event.repeat && $event.preventDefault()" @submit.prevent="emit('submit')">
        <div v-if="draft.previousCount !== undefined" class="flint-conflict" role="alert" tabindex="-1"
             :data-validation-summary="draft.message ? undefined : ''">
          <h2>{{ t('The selection changed.') }}</h2>
          <p>{{ t('No changes were made. Review the updated selection before confirming.') }}</p>
          <div>{{ t('Previously selected: {count}', { count: draft.previousCount }) }}</div>
          <strong>{{ t('Available now: {count}', { count: draft.control.records.length }) }}</strong>
        </div>
        <div v-if="!draft.control.collection" class="flint-action-selection">
          <strong v-if="!draft.control.row && draft.previousCount === undefined">{{ t('Records to update: {count} of {total}', {
            count: draft.control.records.length, total: summary.total,
          }) }}</strong>
          <div v-if="summary.visible.length" class="flint-action-ids">
            <span v-for="row in summary.visible" :key="row.id">#{{ row.id }}</span>
          </div>
          <details v-if="summary.remaining.length">
            <summary>{{ t('Show {count} more', { count: summary.remaining.length }) }}</summary>
            <div class="flint-action-ids"><span v-for="row in summary.remaining" :key="row.id">#{{ row.id }}</span></div>
          </details>
          <details v-if="draft.control.skipped.length">
            <summary>{{ t('Skipped {count}', { count: draft.control.skipped.length }) }}</summary>
            <div v-for="item in summary.excluded" :key="item.id">#{{ item.id }} · {{ item.reason }}</div>
            <div v-if="summary.hidden">{{ t('Unavailable: {count}', { count: summary.hidden }) }}</div>
          </details>
        </div>
        <label v-if="collection && collection.choices.length > 1" class="flint-field">
          {{ t('Records') }}
          <select class="flint-select" :aria-label="t('Records')" :disabled="busy" :value="collection.mode"
            @change="emit('select', ($event.target as HTMLSelectElement).value as CollectionSelectionMode)">
            <option v-for="choice in collection.choices" :key="choice.value" :value="choice.value">{{ choice.label }}</option>
          </select>
        </label>
        <strong v-if="collection?.choices.length === 1">{{ collection.choices[0].label }}</strong>
        <p v-if="collection?.issue" role="status">{{ t(collection.issue) }}</p>
        <p v-if="draft.resolution?.pending" role="status">{{ t('Loading…') }}</p>
        <div v-if="draft.resolution?.retry" role="alert">
          <p class="flint-field-error">{{ t('Could not load the form.') }}</p>
          <button type="button" class="flint-button flint-button-secondary" @click="draft.resolution.retry">{{ t('Retry') }}</button>
        </div>
        <p v-if="formError" role="alert" class="flint-field-error">{{ t(formError) }}</p>
        <p v-if="draft.message" role="alert" data-validation-summary tabindex="-1" class="flint-field-error">{{ t(draft.message) }}</p>
        <EditorField v-for="{ field, value, error, choices, searchUrl, searchPicker } in actionFields(draft, locale.language)" :key="field.key"
          :search-picker="searchPicker"
          :text-tool="actionTextTool(slots, field, draft, busy || !!collection)"
          :prefix="id + '-'" :field="field" :choices="choices" :search-url="searchUrl" allow-empty-selection :model-value="value" :error="error"
          :disabled="busy || !!field.inactive" :read-only-file="false" @update:model-value="emit('change', field.key, $event)" />
        <p v-if="collection?.summary" class="flint-action-selection" role="status" tabindex="-1" data-collection-summary>{{ collection.summary }}</p>
        <p v-if="collection?.unknown">{{ t(collection.submitLabel ? 'Retry is available only until you leave or reload this page.' : 'Check the result before continuing.') }}</p>
        <footer class="flint-actions flint-editor-actions">
          <button class="flint-button flint-button-secondary" type="button" :disabled="!collection && busy" @click="emit('cancel')">{{ t('Close') }}</button>
          <button v-if="!collection || collection.submitLabel" class="flint-button" :class="{ 'flint-confirm-danger': draft.control.action.danger }" type="submit"
                  @click="collection && $event.detail > 1 && $event.preventDefault()"
                  :disabled="collection ? collection.disabled : busy || !!draft.control.disabled || actionFormBlocked(draft)">
            {{ collection?.submitLabel ? t(collection.submitLabel) : draft.control.label }}
          </button>
        </footer>
      </form>
    </div>
  </dialog>
</template>
