<script setup lang="ts">
import { computed, nextTick, ref, useId } from 'vue'

import { oneTimeSecretView, type OneTimeSecretProps } from '../shared/oneTimeSecret.ts'
import { restoreFocus } from '../shared/writeState.ts'
import { vFocusOnMount } from './focusOnMount.ts'
import { useLocale } from './locale.ts'

const props = defineProps<OneTimeSecretProps>()
const id = useId()
const { t } = useLocale()
const hiddenGeneration = ref<number>()
const view = computed(() => oneTimeSecretView(props, hiddenGeneration.value))
const labels = computed(() => view.value.labels)

function toggle() {
  if (props.onToggleConcealed) props.onToggleConcealed()
  else hiddenGeneration.value = view.value.concealed ? undefined : view.value.generation
}

function close() {
  const { focusReturn } = props
  props.onClose()
  if (focusReturn) void nextTick(() => restoreFocus(focusReturn))
}
</script>

<template>
  <section v-if="state.token || view.expired" class="flint-panel flint-form flint-one-time-secret" :aria-labelledby="id">
    <p v-if="view.expired" :id="id" role="status">{{ t(labels.expired) }}</p>
    <template v-else>
      <h3 :id="id">{{ t(labels.title) }}</h3>
      <p>{{ t(labels.hint) }}</p>
      <code class="flint-api-token-secret" dir="ltr"
        :data-concealed="view.concealed ? 'true' : undefined">{{ view.concealed ? '••••••••••••••••' : state.token }}</code>
      <p v-if="kind === 'mcp'" class="flint-field-hint">{{ t('Set {variable} for the process that runs {command}.',
        { variable: 'FLINT_MCP_TOKEN', command: 'flint:mcp' }) }}</p>
      <p v-if="state.copyStatus === 'copied'" role="status">{{ t(labels.copied) }}</p>
      <p v-if="state.copyStatus === 'fallback'" class="flint-field-error" role="alert">{{ t(labels.fallback) }}</p>
    </template>
    <div class="flint-actions">
      <button v-if="!view.expired" v-focus-on-mount="true" type="button" class="flint-button" @click="onCopy">{{ t(labels.copy) }}</button>
      <button v-if="!view.expired && view.showToggle" type="button" class="flint-button flint-button-secondary"
        :aria-pressed="!view.concealed" :disabled="view.toggleDisabled" @click="toggle">
        {{ t(view.concealed ? labels.reveal : labels.hide) }}
      </button>
      <button type="button" class="flint-button flint-button-secondary" @click="close">{{ t(labels.close) }}</button>
    </div>
  </section>
</template>
