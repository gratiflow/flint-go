<script setup lang="ts">
import { router } from '@inertiajs/vue3'
import { onScopeDispose, shallowRef } from 'vue'
import { galleryList, previewListVisits } from '../shared/galleryList.ts'
import ResourceListExample from '../shared/examples/ResourceListPage.vue'

const props = defineProps<{ name: string, onBack: () => void }>()
const list = shallowRef(galleryList())
const stop = previewListVisits(router, props.name, page => { list.value = page })
if (stop) onScopeDispose(stop)
</script>

<template>
  <ResourceListExample :list="list" :on-back="onBack">
    <template v-if="$slots.default" #default><slot /></template>
  </ResourceListExample>
</template>
