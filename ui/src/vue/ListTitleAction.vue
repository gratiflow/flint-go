<script setup lang="ts">
import { router } from '@inertiajs/vue3'
import { computed } from 'vue'

import { createFormURL, formQuerySuffix } from '../shared/list.ts'
import { localized } from '../shared/locale.ts'
import { openResourceForm } from '../shared/presentation.ts'
import Icon from './Icon.vue'
import { useLocale } from './locale.ts'
import { useListContext } from './resourceList.ts'

const { locale, t } = useLocale()
const { props } = useListContext()
const resource = computed(() => props.resource)
const titleAction = computed(() => props.titleAction)
const formSuffix = computed(() => formQuerySuffix(props))
</script>

<template>
  <a v-if="titleAction?.url" class="flint-button" :href="titleAction.url" :data-flint-tooltip="titleAction.tooltip && t(titleAction.tooltip)">
    <Icon name="plus" />{{ localized(locale.language, titleAction.label, titleAction.labels) }}
  </a>
  <p v-else-if="titleAction" class="flint-list-title-hint" :tabindex="titleAction.tooltip ? 0 : undefined" :data-flint-tooltip="titleAction.tooltip && t(titleAction.tooltip)">{{ localized(locale.language, titleAction.label, titleAction.labels) }}</p>
  <a v-else-if="resource.canCreate" data-flint-form-trigger="" data-flint-create="" @click="openResourceForm($event, router, props, locale.language)" class="flint-button" :href="createFormURL(resource, formSuffix)">
    <Icon name="plus" />{{ t('New record') }}
  </a>
</template>
