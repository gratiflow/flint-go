<script setup lang="ts">
import { ref } from 'vue'
import { Select } from '@gratiflow/flint-vue'

const mode = ref('draft')
</script>

<template>
  <label>
    Visibility
    <Select v-model="mode">
      <option value="draft">Draft</option>
      <option value="published">Published</option>
    </Select>
  </label>
</template>
