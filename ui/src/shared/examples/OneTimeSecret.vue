<script setup lang="ts">
import { ref } from 'vue'
import { OneTimeSecret, useOneTimeSecret } from '@gratiflow/flint-vue'

const trigger = ref<HTMLButtonElement | null>(null)
const focusReturn = () => trigger.value
const { state, reveal, copy, toggleConcealed, close } = useOneTimeSecret({ concealable: true })
</script>

<template>
  <button v-if="!state.visible" ref="trigger" type="button" class="flint-button" @click="reveal('flint_demo_once_9f2a')">
    Create demo secret
  </button>
  <OneTimeSecret v-else :state="state" concealable title="Save your integration secret"
    hint="Copy it to your secret manager before closing."
    :on-copy="copy" :on-toggle-concealed="toggleConcealed" :on-close="close"
    :focus-return="focusReturn" />
</template>
