<script setup lang="ts">
import { ref } from 'vue'
import { Checkbox } from '@gratiflow/flint-vue'

const subscribed = ref(true)
</script>

<template>
  <Checkbox v-model="subscribed">Email me weekly</Checkbox>
</template>
