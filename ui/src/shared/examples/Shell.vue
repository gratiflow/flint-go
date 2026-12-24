<script setup lang="ts">
import { Shell, PageHeader, Button, type ShellProps } from '@gratiflow/flint-vue'

defineProps<{ shell: ShellProps, onBack: () => void }>()
</script>

<template>
  <Shell v-bind="shell" title="Newsroom">
    <PageHeader title="Newsroom">
      <Button @click="onBack">Back to gallery</Button>
    </PageHeader>
  </Shell>
</template>
