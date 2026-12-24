<script setup lang="ts">
import { ref } from 'vue'
import { Icon } from '@gratiflow/flint-vue'

const night = ref(false)
</script>

<template>
  <button type="button" class="flint-button" @click="night = !night">
    <Icon :name="night ? 'moon' : 'sun'" />
    {{ night ? 'Night' : 'Day' }}
  </button>
</template>
