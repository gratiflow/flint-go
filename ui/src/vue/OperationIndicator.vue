<script setup lang="ts">
import { Link } from '@inertiajs/vue3'
import { computed } from 'vue'

import { operationIndicator } from '../shared/operations.ts'
import '../shared/operations.css'
import Icon from './Icon.vue'
import { useOperationSummary } from './panelSummary.ts'
import { useLocale } from './locale.ts'

defineOptions({ inheritAttrs: false })
const { locale } = useLocale()
const center = useOperationSummary()
const summary = computed(() => center.value && operationIndicator(center.value, locale.value.language))
</script>

<template>
  <Link v-if="center && summary" :href="center.url" class="flint-icon-button flint-operations-link"
        :aria-label="summary.label" :aria-description="center.partial ? undefined : summary.hint" :title="summary.hint">
    <Icon name="queue" /><span class="flint-operations-label">{{ summary.title }}</span>
    <strong v-if="summary.badge">{{ summary.badge }}</strong>
    <span v-else-if="center.active" class="flint-operations-active" />
  </Link>
</template>
