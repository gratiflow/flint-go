<script setup lang="ts">
import { Link } from '@inertiajs/vue3'
import { computed, useTemplateRef, watch } from 'vue'

import { type InboxController, type NotificationCenter } from '../shared/inbox.ts'
import '../shared/inbox.css'
import { closeDisclosure, handleDisclosure } from '../shared/navigation.ts'
import Icon from './Icon.vue'
import { useInbox } from './inbox.ts'
import { useLocale } from './locale.ts'
import NotificationList from './NotificationList.vue'

const props = defineProps<{ center: NotificationCenter, controller: InboxController }>()
const { t } = useLocale()
const details = useTemplateRef<HTMLDetailsElement>('details')
const state = useInbox(() => props.controller)
const hint = computed(() => t('Unread notifications · {count}', { count: state.value.unread }))
watch(() => props.controller, (active, _, cleanup) => {
  if (details.value) details.value.open = false
  cleanup(() => { if (details.value?.open) active.toggle(false) })
}, { immediate: true })
watch(details, (element, _, cleanup) => {
  if (element) cleanup(handleDisclosure(element))
})
</script>

<template>
  <details ref="details" class="flint-inbox" @toggle="controller.toggle(!!details?.open)">
    <summary class="flint-icon-button" role="button" :aria-label="t('Notifications')" :aria-description="hint" :title="hint">
      <Icon name="bell" />
      <strong v-if="state.unread" aria-hidden="true"><span class="flint-sr-only">{{ state.unread }}</span></strong>
    </summary>
    <div class="flint-inbox-popover">
      <div class="flint-inbox-heading">
        <strong>{{ t('Notifications') }}<span v-if="state.unread" :title="hint"><span class="flint-sr-only">{{ ' ' + t('Unread') + ' ' }}</span>{{ state.unread }}</span></strong>
        <Link :href="center.url" @click="closeDisclosure(details)">{{ t('All notifications') }}</Link>
      </div>
      <NotificationList :controller="controller" view="preview" />
    </div>
  </details>
</template>
