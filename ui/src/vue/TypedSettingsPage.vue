<script setup lang="ts">
import { computed, ref, shallowRef, watch } from 'vue'

import type { EditorValue, Field, ShellProps } from '../shared/contracts.ts'
import { localized } from '../shared/locale.ts'
import { createTypedSettingsEditor, type TypedSettings } from '../shared/typedSettings.ts'
import { focusFirstInvalid } from '../shared/writeState.ts'
import { useDraftGuard } from './composables.ts'
import FieldRenderer from './FieldRenderer.vue'
import { useLocale } from './locale.ts'
import Shell from './Shell.vue'

const props = defineProps<ShellProps & {
  settings: TypedSettings
}>()

const { locale, t } = useLocale()
const title = computed(() => localized(locale.value.language, props.settings.title, props.settings.titles))
const form = ref<HTMLFormElement>()
let editor = createTypedSettingsEditor(props.settings)
const state = shallowRef(editor.getState())
watch(() => props.settings, (settings, previous, cleanup) => {
  if (previous !== undefined) editor = createTypedSettingsEditor(settings)
  state.value = editor.getState()
  cleanup(editor.subscribe(() => { state.value = editor.getState() }))
}, { immediate: true, flush: 'sync' })
useDraftGuard(() => state.value.dirty || state.value.busy, {
  get save() { return editor.getState().disabled ? undefined : () => !!form.value?.reportValidity() && editor.save() },
  revision: () => editor.getState(),
})
watch(() => state.value.validation, validation => {
  if (validation) focusFirstInvalid(form.value)
}, { flush: 'post' })

function fieldWithPlaceholder(field: Field): Field {
  if (field.kind === 'password' && state.value.savedSecrets[field.key] && !field.placeholder) {
    return { ...field, placeholder: '••••••••' }
  }
  return field
}

</script>

<template>
  <Shell v-bind="props" :title="title" :active="settings.url">
    <header class="flint-heading">
      <h1>{{ title }}</h1>
    </header>
    <p v-if="settings.description" class="flint-muted">{{ settings.description }}</p>
    <form ref="form" class="flint-panel flint-form" @submit.prevent="editor.save">
      <p v-if="state.message" class="flint-alert" tabindex="-1" role="alert">{{ t(state.message) }}</p>
      <FieldRenderer
        v-for="field in settings.fields"
        :key="field.key"
        :field="fieldWithPlaceholder(field)"
        :model-value="state.values[field.key] as EditorValue"
        :choices="settings.choices?.[field.key]"
        :record="state.values"
        :error="state.errors[field.key]"
        :disabled="state.disabled"
        @update:model-value="editor.change(field.key, $event)"
      />
      <div v-if="settings.saveUrl" class="flint-actions">
        <button class="flint-button" type="submit" :disabled="state.disabled">{{ t('Save') }}</button>
      </div>
    </form>
  </Shell>
</template>
