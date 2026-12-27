<script setup lang="ts">
import { Link, router } from '@inertiajs/vue3'
import { computed, ref, shallowRef, watch } from 'vue'

import '../shared/apiTokens.css'
import {
  apiTokenView,
  createAPITokensAdmin,
  type APITokensAdminScreen,
} from '../shared/apiTokens.ts'
import type { ShellProps } from '../shared/contracts.ts'
import { useLocale } from './locale.ts'
import SettingsFrame from './SettingsFrame.vue'

const props = defineProps<ShellProps & { apiTokensAdmin: APITokensAdminScreen }>()
const { locale, t } = useLocale()
const controller = computed(() => createAPITokensAdmin(props.apiTokensAdmin, router))
const state = shallowRef(controller.value.getState())
watch(controller, (active, _, cleanup) => {
  state.value = active.getState()
  cleanup(active.subscribe(() => { state.value = active.getState() }))
  cleanup(active.start())
}, { immediate: true })

const query = ref(props.apiTokensAdmin.query)
const status = ref(props.apiTokensAdmin.status)
const userId = ref(props.apiTokensAdmin.userId)
watch(() => props.apiTokensAdmin, next => {
  query.value = next.query
  status.value = next.status
  userId.value = next.userId
})

const hasFilters = computed(() => Boolean(props.apiTokensAdmin.query || props.apiTokensAdmin.status !== 'all' || props.apiTokensAdmin.userId))
const rows = computed(() => state.value.tokens.map(item => ({
  item,
  view: apiTokenView(item, locale.value.language),
})))
</script>

<template>
  <SettingsFrame
    v-bind="props"
    :title="controller.labels.title"
    :active-settings-url="apiTokensAdmin.url"
    :back="apiTokensAdmin.back"
    :back-label="apiTokensAdmin.backLabel"
  >
    <div class="flint-settings-stack flint-api-tokens">
      <div class="flint-api-tokens__toolbar">
        <div>
          <p class="flint-field-hint">
            {{ t('Review tokens here. With permission, you can revoke tokens and remove expired ones. Secret values are hidden.') }}
            ({{ t('{count} total', { count: state.total }) }})
          </p>
          <p v-if="apiTokensAdmin.personalUrl" class="flint-field-hint">
            {{ t('To create your own token, go to') }}
            <Link :href="apiTokensAdmin.personalUrl">{{ t('Personal settings') }} → {{ t('API tokens') }}</Link>.
          </p>
        </div>
        <div v-if="apiTokensAdmin.switchUrl || (apiTokensAdmin.canPrune && apiTokensAdmin.pruneUrl)" class="flint-api-tokens__toolbar-actions">
          <Link v-if="apiTokensAdmin.switchUrl" :href="apiTokensAdmin.switchUrl" class="flint-button flint-button-secondary">
            {{ t(controller.labels.switchTitle) }}
          </Link>
          <button v-if="apiTokensAdmin.canPrune && apiTokensAdmin.pruneUrl" type="button" class="flint-button flint-button-secondary"
            :disabled="state.busy" @click="controller.prune">
            {{ t('Prune expired') }}
          </button>
        </div>
      </div>

      <search class="flint-panel flint-api-tokens-search">
        <form
          method="get"
          :action="apiTokensAdmin.url"
          :aria-label="t('Filter API tokens')"
          @submit.prevent="controller.applyFilters(query, status, userId)"
        >
          <div class="flint-field">
            <label for="admin-tokens-q">{{ t('Search') }}</label>
            <input id="admin-tokens-q" v-model="query" name="q" type="search" :placeholder="t(controller.labels.search)">
          </div>
          <div class="flint-field">
            <label for="admin-tokens-status">{{ t('Status') }}</label>
            <select id="admin-tokens-status" v-model="status" name="status">
              <option value="all">{{ t('All statuses') }}</option>
              <option value="active">{{ t('Active tokens') }}</option>
              <option value="expired">{{ t('Expired tokens') }}</option>
            </select>
          </div>
          <div class="flint-field">
            <label for="admin-tokens-user">{{ t('Owner ID') }}</label>
            <input id="admin-tokens-user" v-model="userId" name="user_id" autocorrect="off" spellcheck="false">
          </div>
          <div class="flint-api-tokens-search__actions">
            <button type="submit" class="flint-button" :disabled="state.busy">{{ t('Apply') }}</button>
            <Link v-if="hasFilters" :href="apiTokensAdmin.url" class="flint-button flint-button-secondary">{{ t('Reset') }}</Link>
          </div>
        </form>
      </search>

      <p v-if="state.error" class="flint-field-error" role="alert">{{ t(state.error) }}</p>
      <p v-else-if="state.notice" role="status">{{ t(state.notice) }}</p>

      <ul v-if="rows.length" class="flint-panel flint-api-token-list">
        <li v-for="{ item, view } in rows" :key="item.id" class="flint-api-token-item">
          <div class="flint-api-token-item__main">
            <div class="flint-api-token-item__header">
              <h3>{{ item.name }}</h3>
              <span class="flint-record-badge" :data-tone="view.tone">{{ view.status }}</span>
            </div>
            <p class="flint-api-token-item__owner">
              {{ t('Owner') }}: <strong>{{ item.ownerLabel }}</strong>
              <template v-if="item.ownerEmail && item.ownerEmail !== item.ownerLabel"> ({{ item.ownerEmail }})</template>
              · ID {{ item.userId }}
            </p>
            <div class="flint-api-token-chips">
              <span v-for="scope in item.scopes" :key="scope" class="flint-api-token-chip">
                {{ scope === '*' ? t('Full access (*)') : scope }}
              </span>
            </div>
            <div class="flint-api-token-item__meta">
              <time :datetime="item.createdAt">{{ view.created }}</time>
              <span>{{ view.lastUsed }}</span>
              <span>{{ view.expires }}</span>
            </div>
          </div>
          <div v-if="item.revokeUrl || item.revokeAllOwnerUrl" class="flint-api-token-item__actions">
            <button
              v-if="item.revokeUrl"
              type="button"
              class="flint-button flint-button-danger"
              :aria-label="`${t('Revoke')} ${item.name}`"
              :disabled="state.busy"
              @click="controller.revoke(item)"
            >
              {{ t('Revoke') }}
            </button>
            <button
              v-if="item.revokeAllOwnerUrl"
              type="button"
              class="flint-button flint-button-secondary"
              :aria-label="`${t(controller.labels.revokeAll)} ${item.ownerLabel}`"
              :disabled="state.busy"
              @click="controller.revokeAllForOwner(item)"
            >
              {{ t(controller.labels.revokeAll) }}
            </button>
          </div>
        </li>
      </ul>
      <p v-else class="flint-panel flint-section">{{ t(controller.labels.empty) }}</p>

      <nav v-if="apiTokensAdmin.previousUrl || apiTokensAdmin.nextUrl" class="flint-pagination" :aria-label="t('Pagination')">
        <Link v-if="apiTokensAdmin.previousUrl" :href="apiTokensAdmin.previousUrl" class="flint-button flint-button-secondary">
          {{ t('Previous') }}
        </Link>
        <Link v-if="apiTokensAdmin.nextUrl" :href="apiTokensAdmin.nextUrl" class="flint-button flint-button-secondary">
          {{ t('Next') }}
        </Link>
      </nav>
    </div>
  </SettingsFrame>
</template>
