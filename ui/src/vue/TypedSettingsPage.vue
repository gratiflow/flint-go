<script setup lang="ts">
import { computed, ref } from 'vue'

import type { EditorValue, Field, FieldChoice, Localized, ShellProps, Values } from '../shared/contracts.ts'
import { notifyServer } from '../shared/feedback.ts'
import { localized } from '../shared/locale.ts'
import { requestJSON } from '../shared/request.ts'
import { useDraftGuard } from './composables.ts'
import FieldRenderer from './FieldRenderer.vue'
import { useLocale } from './locale.ts'
import Shell from './Shell.vue'

const props = defineProps<ShellProps & {
  settings: {
    id: string
    title: string
    titles?: Localized
    description?: string
    url: string
    saveUrl?: string
    revision: string
    fields: Field[]
    values: Values
    choices?: Record<string, FieldChoice[]>
    hasSavedValues?: Record<string, boolean>
  }
}>()

const { locale, t } = useLocale()
const title = computed(() => localized(locale.value.language, props.settings.title, props.settings.titles))
const values = ref<Values>({ ...props.settings.values })
const revision = ref(props.settings.revision)
const savedSecrets = ref<Record<string, boolean>>({ ...props.settings.hasSavedValues })
const errors = ref<Record<string, string>>({})
const dirty = ref(false)
const busy = ref(false)
const message = ref('')
useDraftGuard(() => dirty.value)

function fieldWithPlaceholder(field: Field): Field {
  if (field.kind === 'password' && savedSecrets.value[field.key] && !field.placeholder) {
    return { ...field, placeholder: '••••••••' }
  }
  return field
}

function updateValue(key: string, next: EditorValue) {
  values.value = { ...values.value, [key]: next }
  dirty.value = true
  if (errors.value[key]) {
    const copy = { ...errors.value }
    delete copy[key]
    errors.value = copy
  }
}

async function save() {
  if (!props.settings.saveUrl || busy.value) return
  busy.value = true
  errors.value = {}
  message.value = ''
  try {
    const { response, data } = await requestJSON<{
      revision?: string
      values?: Values
      hasSavedValues?: Record<string, boolean>
      errors?: Record<string, string>
      message?: string
    }>(props.settings.saveUrl, 'POST', { revision: revision.value, values: values.value })
    if (!response.ok) {
      if (data.errors) errors.value = data.errors
      message.value = data.message || t('Check the submitted fields.')
      return
    }
    if (data.revision) revision.value = data.revision
    if (data.values) values.value = data.values
    if (data.hasSavedValues) savedSecrets.value = data.hasSavedValues
    dirty.value = false
    notifyServer(data.notification)
  } finally {
    busy.value = false
  }
}
</script>

<template>
  <Shell v-bind="props" :title="title" :active="settings.url">
    <header class="flint-heading">
      <h1>{{ title }}</h1>
    </header>
    <p v-if="settings.description" class="flint-muted">{{ settings.description }}</p>
    <p v-if="message" class="flint-alert" role="alert">{{ message }}</p>
    <form class="flint-panel flint-form" @submit.prevent="save">
      <fieldset :disabled="busy || !settings.saveUrl">
        <FieldRenderer
          v-for="field in settings.fields"
          :key="field.key"
          :field="fieldWithPlaceholder(field)"
          :model-value="values[field.key] as EditorValue"
          :choices="settings.choices?.[field.key]"
          :record="values"
          :error="errors[field.key]"
          :disabled="busy || !settings.saveUrl"
          @update:model-value="updateValue(field.key, $event)"
        />
        <div v-if="settings.saveUrl" class="flint-actions">
          <button class="flint-button" type="submit" :disabled="busy">{{ t('Save') }}</button>
        </div>
      </fieldset>
    </form>
  </Shell>
</template>
