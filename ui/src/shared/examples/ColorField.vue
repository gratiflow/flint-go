<script setup lang="ts">
import { ref } from 'vue'
import { ColorField } from '@gratiflow/flint-vue'

const color = ref('#1d56b5')
</script>

<template>
  <ColorField id="brand-color" v-model="color" :disabled="false" />
</template>
