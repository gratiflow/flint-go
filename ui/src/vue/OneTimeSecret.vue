<script setup lang="ts">
import { computed, useId } from 'vue'

import { secretLabels, type SecretProps } from '../shared/oneTimeSecret.ts'
import { vFocusOnMount } from './focusOnMount.ts'
import { useLocale } from './locale.ts'

const props = defineProps<SecretProps>()
const id = useId()
const { t } = useLocale()
const labels = computed(() => secretLabels[props.kind])
</script>

<template>
  <section class="flint-panel flint-form flint-one-time-secret" :aria-labelledby="id">
    <h3 :id="id">{{ t(labels.title) }}</h3>
    <p>{{ t(labels.hint) }}</p>
    <code class="flint-api-token-secret" dir="ltr">{{ state.token }}</code>
    <p v-if="kind === 'mcp'" class="flint-field-hint">{{ t('Set {variable} for the process that runs {command}.',
      { variable: 'FLINT_MCP_TOKEN', command: 'flint:mcp' }) }}</p>
    <p v-if="state.copyStatus === 'copied'" role="status">{{ t(labels.copied) }}</p>
    <p v-if="state.copyStatus === 'fallback'" class="flint-field-error" role="alert">{{ t(labels.fallback) }}</p>
    <div class="flint-actions">
      <button v-focus-on-mount="true" type="button" class="flint-button" @click="onCopy">{{ t(labels.copy) }}</button>
      <button type="button" class="flint-button flint-button-secondary" @click="onClose">{{ t('Close') }}</button>
    </div>
  </section>
</template>
