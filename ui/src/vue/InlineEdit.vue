<script setup lang="ts">
import { useWidget } from './widgetContext.ts'
import { router } from '@inertiajs/vue3'
import { computed, nextTick, ref, shallowRef, watch } from 'vue'
import { canSaveInline, inlineDraft, inlineEnabled, inlineInput, sameInlineCell, saveInline, type InlineDraft, type InlineProps } from '../shared/inlineEdit.ts'
import { useDraftGuard } from './composables.ts'
import { useLocale } from './locale.ts'
import Icon from './Icon.vue'

const widget = useWidget()
const props = defineProps<InlineProps & { trackEditor: () => () => void }>()
const { t } = useLocale()
const input = computed(() => inlineInput(props))
const title = computed(() => t('Edit {name} in table', { name: input.value.label }))
const trigger = ref<HTMLButtonElement>()
const control = ref<HTMLInputElement | HTMLSelectElement>()
const draft = shallowRef<InlineDraft>()
const error = ref('')
const busy = ref(false)
const active = computed(() => !!draft.value && inlineEnabled(props) && sameInlineCell(props, draft.value))
useDraftGuard(() => active.value && !draft.value?.saved && (busy.value || draft.value?.value !== input.value.value), {
  get save() { return !busy.value && canSaveInline(props, draft.value) ? () => save(true) : undefined },
  revision: () => draft.value,
})
watch(active, (open, _, cleanup) => {
  if (open) cleanup(props.trackEditor())
})
function open() {
  draft.value = inlineDraft(props)
  error.value = ''
  void nextTick(() => control.value?.focus())
}
function close() {
  if (busy.value) return
  draft.value = undefined
  void nextTick(() => trigger.value?.focus())
}
function change(event: Event) {
  if (draft.value && !busy.value) draft.value = { ...draft.value, value: (event.target as HTMLInputElement).value }
}
async function save(forLeave = false) {
  const submitted = draft.value
  if (busy.value || props.blocked || !submitted || submitted.stopped || !control.value?.reportValidity()) return false
  busy.value = true
  const result = await saveInline(props, submitted, forLeave ? undefined : router, widget)
  busy.value = false
  if (submitted !== draft.value || !sameInlineCell(props, submitted)) return false
  if (typeof result !== 'string') {
    draft.value = { ...submitted, saved: result.saved, stopped: !result.saved }
    error.value = result.message
    return result.saved
  }
  error.value = result
  if (!result) close()
  else void nextTick(() => control.value?.focus())
  return false
}
</script>

<template>
  <slot v-if="!inlineEnabled(props)" />
  <button v-else-if="!draft || !sameInlineCell(props, draft)" ref="trigger" :disabled="blocked || busy" class="flint-inline-trigger" type="button"
          :title="title" :aria-description="title" @click="open">
    <slot /><Icon name="pencil" />
  </button>
  <form v-else class="flint-inline-editor" data-grid-editing="" @submit.prevent="save()" @keydown.esc.prevent="close">
    <select v-if="input.options" ref="control" :value="draft.value" @change="change" :disabled="busy || blocked || draft.saved || draft.stopped" :required="field.required"
            :aria-label="input.label" :aria-invalid="!!error">
      <option v-if="input.canClear" value="">—</option>
      <option v-for="item in input.options" :key="item.value" :value="item.value">{{ item.label }}</option>
    </select>
    <input v-else ref="control" :value="draft.value" @input="change" :disabled="busy || blocked || draft.saved || draft.stopped" :required="field.required"
           :inputmode="field.kind === 'integer' ? 'numeric' : undefined" :aria-label="input.label" :aria-invalid="!!error">
    <button class="flint-list-action" type="submit" :disabled="busy || blocked || draft.stopped" :aria-label="t(draft.saved ? 'Refresh list' : 'Save')">
      <Icon :name="draft.saved ? 'refresh' : 'check'" />
    </button>
    <button class="flint-list-action" type="button" :disabled="busy" :aria-label="t('Cancel')" @click="close"><Icon name="close" /></button>
    <small v-if="error" class="flint-field-error" role="alert">{{ error }}</small>
  </form>
</template>
