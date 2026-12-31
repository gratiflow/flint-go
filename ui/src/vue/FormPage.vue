<script setup lang="ts">
import { watchWidgetReturn } from '../shared/widgetVisit.ts'
import { router } from '@inertiajs/vue3'
import { onScopeDispose } from 'vue'
import type { FormProps } from '../shared/contracts.ts'
import FormEditor from './FormEditor.vue'

onScopeDispose(watchWidgetReturn(router))
const props = defineProps<FormProps>()
</script>

<template>
  <FormEditor :key="submitUrl ?? JSON.stringify([resource.url, record?.id, mode])" v-bind="props" />
</template>
