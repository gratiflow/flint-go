<script setup lang="ts">
import { router } from '@inertiajs/vue3'
import { computed, ref, shallowRef, watch } from 'vue'

import '../shared/apiTokens.css'
import {
  apiTokenView,
  createAPITokens,
  lifetimeLabel,
  scopeDescription,
  scopeLabel,
  type APITokensScreen,
} from '../shared/apiTokens.ts'
import type { ShellProps } from '../shared/contracts.ts'
import { useLocale } from './locale.ts'
import SettingsFrame from './SettingsFrame.vue'

const props = defineProps<ShellProps & { apiTokens: APITokensScreen }>()
const { locale, t } = useLocale()
const controller = computed(() => createAPITokens(props.apiTokens, router))
const state = shallowRef(controller.value.getState())
watch(controller, (active, _, cleanup) => {
  state.value = active.getState()
  cleanup(active.subscribe(() => { state.value = active.getState() }))
  cleanup(active.start())
}, { immediate: true })

const selectedDays = ref(String(props.apiTokens.defaultLifetimeDays))
watch([() => props.apiTokens.defaultLifetimeDays, () => state.value.creating], ([days, creating]) => {
  if (creating) selectedDays.value = String(days)
})

const rows = computed(() => state.value.tokens.map(item => ({
  item,
  view: apiTokenView(item, locale.value.language),
})))
const idle = computed(() => !state.value.creating && !state.value.revokingAll && !state.value.token && !state.value.busy)
const fieldPrefix = computed(() => state.value.creating ? 'api-token' : 'api-token-revoke-all')
</script>

<template>
  <SettingsFrame
    v-bind="props"
    title="API tokens"
    :active-settings-url="apiTokens.issueUrl"
    :back="apiTokens.back"
    :back-label="apiTokens.backLabel"
  >
    <div class="flint-settings-stack flint-api-tokens">
      <div class="flint-api-tokens__toolbar">
        <p class="flint-field-hint">
          {{ apiTokens.unavailableReason
            ? t(apiTokens.unavailableReason)
            : t('Create personal access tokens to authenticate external API clients with scoped permissions.') }}
        </p>
        <div class="flint-api-tokens__toolbar-actions">
          <a v-if="apiTokens.ssoReauthUrl && !apiTokens.freshSso" :href="apiTokens.ssoReauthUrl" class="flint-button flint-button-secondary">
            {{ t('Re-authenticate with SSO') }}
          </a>
          <button v-if="apiTokens.canIssue && idle" type="button" class="flint-button" @click="controller.open">
            {{ t('Create token') }}
          </button>
          <button
            v-if="apiTokens.revokeAllUrl && idle && state.tokens.length"
            type="button"
            class="flint-button flint-button-danger"
            @click="controller.openRevokeAll"
          >
            {{ t('Revoke all') }}
          </button>
        </div>
      </div>

      <form
        v-if="state.creating || (state.revokingAll && apiTokens.revokeAllUrl)"
        :ref="controller.bindForm"
        class="flint-panel flint-form"
        method="post"
        :action="state.creating ? apiTokens.issueUrl : apiTokens.revokeAllUrl"
        autocomplete="off"
        :aria-labelledby="state.creating ? 'api-token-create-heading' : 'api-token-revoke-all-heading'"
        @submit.prevent="state.creating ? controller.submit($event.currentTarget) : controller.submitRevokeAll($event.currentTarget)"
      >
        <template v-if="state.creating">
          <h3 id="api-token-create-heading">{{ t('Create API token') }}</h3>
          <div class="flint-field">
            <label for="api-token-name">{{ t('Token name') }}</label>
            <input id="api-token-name" name="name" maxlength="80" required autofocus>
          </div>

          <div v-if="apiTokens.lifetimes.length" class="flint-field">
            <label for="api-token-days">{{ t('Expiration') }}</label>
            <select id="api-token-days" v-model="selectedDays" name="days">
              <option v-for="lt in apiTokens.lifetimes" :key="lt.days" :value="String(lt.days)">
                {{ lifetimeLabel(lt, locale.language) }}
              </option>
            </select>
          </div>

          <fieldset class="flint-api-token-fieldset">
            <legend>{{ t('Scopes') }}</legend>
            <div class="flint-api-token-scopes">
              <label v-for="scope in apiTokens.scopes" :key="scope.key" class="flint-api-token-scope">
                <input
                  type="checkbox"
                  name="scopes"
                  :value="scope.key"
                  :checked="state.selectedScopes.includes(scope.key)"
                  :disabled="state.busy || state.wildcard"
                  @change="controller.toggleScope(scope.key, ($event.target as HTMLInputElement).checked)"
                >
                <span class="flint-api-token-scope__body">
                  <strong>{{ scopeLabel(scope, locale.language) }}</strong>
                  <span class="flint-api-token-scope__key">{{ scope.key }}</span>
                  <small v-if="scopeDescription(scope, locale.language)" class="flint-field-hint">
                    {{ scopeDescription(scope, locale.language) }}
                  </small>
                </span>
              </label>
              <label v-if="apiTokens.allowWildcard" class="flint-api-token-scope">
                <input
                  type="checkbox"
                  name="wildcard"
                  value="1"
                  :checked="state.wildcard"
                  :disabled="state.busy"
                  @change="controller.toggleWildcard(($event.target as HTMLInputElement).checked)"
                >
                <span class="flint-api-token-scope__body">
                  <strong>{{ t('Full access (*)') }}</strong>
                  <span class="flint-api-token-scope__key">*</span>
                  <small class="flint-field-hint">{{ t('Grants every API scope available to your account.') }}</small>
                </span>
              </label>
            </div>
          </fieldset>
        </template>
        <template v-else>
          <h3 id="api-token-revoke-all-heading">{{ t('Revoke all API tokens') }}</h3>
          <p class="flint-field-hint">{{ t('Every personal access token for your account will stop working immediately.') }}</p>
        </template>

        <div v-if="!apiTokens.freshSso" class="flint-field">
          <label :for="`${fieldPrefix}-current`">{{ t('Current password') }}</label>
          <input :id="`${fieldPrefix}-current`" name="current" type="password" required :autofocus="state.revokingAll"
            autocomplete="current-password" :disabled="state.busy">
        </div>
        <div v-if="apiTokens.requiresMfa" class="flint-field">
          <label :for="`${fieldPrefix}-code`">{{ t(controller.codeLabel) }}</label>
          <input :id="`${fieldPrefix}-code`" name="code" type="password" required maxlength="32"
            :autofocus="state.revokingAll && apiTokens.freshSso" autocomplete="one-time-code" :disabled="state.busy">
        </div>
        <div class="flint-actions">
          <button type="submit" class="flint-button" :class="{ 'flint-button-danger': state.revokingAll }" :disabled="state.busy">
            {{ t(state.creating ? 'Create token' : 'Revoke all') }}
          </button>
          <button v-if="apiTokens.requiresMfa && apiTokens.sendCodeUrl" type="button" class="flint-button flint-button-secondary"
            :disabled="state.busy" @click="controller.sendCode">
            {{ t('Send verification code') }}
          </button>
          <button type="button" class="flint-button flint-button-secondary" :disabled="state.busy" @click="controller.close">
            {{ t('Cancel') }}
          </button>
        </div>
      </form>

      <section v-if="state.token" class="flint-panel flint-form" aria-labelledby="api-token-issued">
        <h3 id="api-token-issued">{{ t('Save your API token now') }}</h3>
        <p>{{ t('You can only see this token once. Store it securely and send it in the Authorization: Bearer header.') }}</p>
        <code class="flint-api-token-secret" dir="ltr">{{ state.token }}</code>
        <div class="flint-actions">
          <button type="button" class="flint-button" autofocus @click="controller.copy">{{ t('Copy token') }}</button>
          <button type="button" class="flint-button flint-button-secondary" @click="controller.close">{{ t('Close') }}</button>
        </div>
      </section>

      <p v-if="state.error" class="flint-field-error" role="alert">{{ t(state.error) }}</p>
      <p v-else-if="state.notice" role="status">{{ t(state.notice) }}</p>

      <ul v-if="rows.length" class="flint-panel flint-api-token-list">
        <li v-for="{ item, view } in rows" :key="item.id" class="flint-api-token-item">
          <div class="flint-api-token-item__main">
            <div class="flint-api-token-item__header">
              <h3>{{ item.name }}</h3>
              <span class="flint-record-badge" :data-tone="view.tone">{{ view.status }}</span>
            </div>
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
          <div v-if="item.revokeUrl" class="flint-api-token-item__actions">
            <button
              type="button"
              class="flint-button flint-button-danger"
              :aria-label="`${t('Revoke')} ${item.name}`"
              :disabled="!idle"
              @click="controller.revoke(item)"
            >
              {{ t('Revoke') }}
            </button>
          </div>
        </li>
      </ul>
      <p v-else-if="!state.creating && !apiTokens.unavailable" class="flint-panel flint-section">
        {{ t('No API tokens yet.') }}
      </p>
    </div>
  </SettingsFrame>
</template>
