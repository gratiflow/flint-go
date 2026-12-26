<script setup lang="ts">
import { MediaPreview } from '@gratiflow/flint-vue'

const sampleImage = 'data:image/png;base64,iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR42mNk+M9QDwADhgGAWjR9awAAAABJRU5ErkJggg=='
</script>

<template>
  <MediaPreview :src="sampleImage" mime="image/png" alt="Lesson preview" downloadable />
</template>
