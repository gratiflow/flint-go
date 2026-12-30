<script setup lang="ts">
import type { ActionDescriptor, CollectionAction, PageProps } from '@gratiflow/flint-vue'
import ActionDesk from '../ActionDesk.vue'
import type { DeskData } from './actionDesk'

defineProps<PageProps<DeskData<ActionDescriptor, CollectionAction>>>()
</script>

<template>
  <ActionDesk :title="page.title" :locale="locale" :data="data" :tickets="false" />
</template>
