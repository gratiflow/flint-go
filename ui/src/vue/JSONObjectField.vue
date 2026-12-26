<script setup lang="ts">
import { computed } from 'vue'

import type { EditorValue, Field } from '../shared/contracts.ts'
import { localized } from '../shared/locale.ts'
import { useLocale } from './locale.ts'

const props = defineProps<{
  id: string
  field: Field
  modelValue?: EditorValue
  disabled: boolean
  errorId?: string
}>()
const emit = defineEmits<{ 'update:modelValue': [value: EditorValue] }>()
const { locale } = useLocale()
const subfields = computed(() => props.field.jsonObject?.fields ?? [])
const choices = computed(() => props.field.jsonObject?.choices ?? {})
const current = computed<Record<string, unknown>>(() =>
  props.modelValue && typeof props.modelValue === 'object' && !Array.isArray(props.modelValue)
    ? props.modelValue as Record<string, unknown>
    : {})

function setSub(key: string, nextVal: unknown) {
  emit('update:modelValue', { ...current.value, [key]: nextVal } as EditorValue)
}
</script>

<template>
  <fieldset :id="id" class="flint-json-object" :aria-describedby="errorId" :disabled="disabled">
    <div class="flint-json-object-grid">
      <div v-for="sf in subfields" :key="sf.key" class="flint-field">
        <label :for="`${id}-${sf.key}`">
          {{ localized(locale.language, sf.label, sf.labels) }}{{ sf.required ? ' *' : '' }}
        </label>
        <select v-if="choices[sf.key]" :id="`${id}-${sf.key}`" :value="String(current[sf.key] ?? '')"
          :required="sf.required" :disabled="disabled"
          @change="setSub(sf.key, ($event.currentTarget as HTMLSelectElement).value)">
          <option v-if="!sf.required" value="">—</option>
          <option v-for="c in choices[sf.key]" :key="c.value" :value="c.value">
            {{ localized(locale.language, c.label, c.labels) }}
          </option>
        </select>
        <input v-else-if="sf.kind === 'boolean'" :id="`${id}-${sf.key}`" type="checkbox"
          :checked="current[sf.key] === true" :disabled="disabled"
          @change="setSub(sf.key, ($event.currentTarget as HTMLInputElement).checked)">
        <textarea v-else-if="sf.kind === 'textarea'" :id="`${id}-${sf.key}`"
          :value="String(current[sf.key] ?? '')" :required="sf.required" :disabled="disabled"
          @input="setSub(sf.key, ($event.currentTarget as HTMLTextAreaElement).value)" />
        <input v-else :id="`${id}-${sf.key}`"
          :type="sf.kind === 'password' ? 'password' : sf.kind === 'date' ? 'date' : sf.kind === 'color' ? 'color' : 'text'"
          :inputmode="sf.kind === 'integer' ? 'numeric' : sf.kind === 'float' ? 'decimal' : undefined"
          :value="current[sf.key] == null ? '' : String(current[sf.key])" :required="sf.required" :disabled="disabled"
          @input="setSub(sf.key, ($event.currentTarget as HTMLInputElement).value)">
      </div>
    </div>
  </fieldset>
</template>
