<script setup lang="ts">
import { ref } from 'vue'
import { Button } from '@gratiflow/flint-vue'

const drafts = ref(1)
</script>

<template>
  <Button icon="plus" @click="drafts++">Add draft ({{ drafts }})</Button>
</template>
