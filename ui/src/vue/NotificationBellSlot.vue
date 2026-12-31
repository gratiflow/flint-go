<script setup lang="ts">
import { inject } from 'vue'
import { shellInbox } from './panelSummary.ts'
import type { SlotProps } from '../shared/contracts.ts'
import NotificationBell from './NotificationBell.vue'

defineProps<SlotProps>()
const controller = inject(shellInbox, undefined)
</script>

<template>
  <NotificationBell v-if="notificationCenter && controller" :center="notificationCenter" :controller="controller" />
</template>
