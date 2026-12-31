<script setup lang="ts">
import type { CustomWidgetProps } from '@gratiflow/flint-vue'
import InboxLink from './InboxLink.vue'
import OperationLink from './OperationLink.vue'

interface ApprovalWidgetData {
  summary: string
  pending: number
}

defineProps<CustomWidgetProps<ApprovalWidgetData>>()
</script>

<template>
  <div data-consumer-widget="approval-summary">
    <p>{{ data?.summary }}</p>
    <strong>{{ data?.pending ?? 0 }}</strong>
    <div class="flint-actions"><InboxLink /><OperationLink /></div>
  </div>
</template>
