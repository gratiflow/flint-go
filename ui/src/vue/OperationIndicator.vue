<script setup lang="ts">
import { Link } from '@inertiajs/vue3'
import { computed } from 'vue'

import { operationSummary } from '../shared/operations.ts'
import '../shared/operations.css'
import Icon from './Icon.vue'
import { useOperationSummary } from './panelSummary.ts'
import { useLocale } from './locale.ts'

defineOptions({ inheritAttrs: false })
const { t, locale } = useLocale()
const center = useOperationSummary()
const hint = computed(() => center.value && operationSummary(center.value, locale.value.language))
</script>

<template>
  <Link v-if="center" :href="center.url" class="flint-icon-button flint-operations-link"
        :aria-label="t('My operations')" :aria-description="hint" :title="hint">
    <Icon name="queue" /><span class="flint-operations-label">{{ t('My operations') }}</span>
    <strong v-if="center.unread">{{ center.unread }}</strong>
    <span v-else-if="center.active" class="flint-operations-active" />
  </Link>
</template>
