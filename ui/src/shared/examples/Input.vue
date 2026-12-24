<script setup lang="ts">
import { ref } from 'vue'
import { Input } from '@gratiflow/flint-vue'

const title = ref('Night train')
</script>

<template>
  <label>
    Title
    <Input v-model="title" />
  </label>
  <output>{{ title.length }} characters</output>
</template>
