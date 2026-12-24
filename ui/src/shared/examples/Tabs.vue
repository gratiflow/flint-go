<script setup lang="ts">
import { Tabs } from '@gratiflow/flint-vue'

const items = [{ key: 'draft', label: 'Drafts' }, { key: 'live', label: 'Published' }]
</script>

<template>
  <Tabs v-slot="{ item }" :items="items" label="Articles">
    {{ item.key === 'draft' ? 'Night train' : 'A weekend by the coast' }}
  </Tabs>
</template>
