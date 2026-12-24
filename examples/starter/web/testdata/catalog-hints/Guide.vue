<script setup lang="ts">
import { PageHeader, Panel, useLocale } from '@gratiflow/flint-vue'

const { t } = useLocale()
</script>

<template>
  <PageHeader :title="t('catalog.guide')" />
  <Panel>{{ t('catalog.codeHint') }}</Panel>
</template>
