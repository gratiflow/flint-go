<script setup lang="ts">
import { router } from '@inertiajs/vue3'
import { computed, shallowRef, watch } from 'vue'

import '../shared/apiTokens.css'
import type { ShellProps } from '../shared/contracts.ts'
import { monitorTime } from '../shared/monitor.ts'
import { createServiceKeys, serviceActions, type ServiceKeysScreen } from '../shared/serviceKeys.ts'
import Badge from './Badge.vue'
import Button from './Button.vue'
import { useLocale } from './locale.ts'
import Modal from './Modal.vue'
import SettingsFrame from './SettingsFrame.vue'

const props = defineProps<ShellProps & { serviceKeys: ServiceKeysScreen }>()
const { locale, t } = useLocale()
const controller = computed(() => createServiceKeys(props.serviceKeys, router))
const state = shallowRef(controller.value.getState())
watch(controller, (active, _, cleanup) => {
  state.value = active.getState()
  cleanup(active.subscribe(() => { state.value = active.getState() }))
  cleanup(active.start())
}, { immediate: true })
const form = computed(() => state.value.form)

function submit(event: Event) {
  if (event.currentTarget instanceof HTMLFormElement) void controller.value.submit(new FormData(event.currentTarget))
}
</script>

<template>
  <SettingsFrame v-bind="props" title="Service keys" :active-settings-url="serviceKeys.url"
    :back="serviceKeys.back" :back-label="serviceKeys.backLabel">
    <div class="flint-settings-stack flint-api-tokens flint-service-keys">
      <div class="flint-api-tokens__toolbar">
        <p class="flint-field-hint">{{ t('Service clients use API keys to access resources without a user account.') }}</p>
        <Button v-if="serviceKeys.canManage" aria-haspopup="dialog" @click="controller.open('create')">
          {{ t(serviceActions.create) }}
        </Button>
      </div>
      <p v-if="!serviceKeys.clients.length" class="flint-panel flint-section">{{ t('No service clients yet.') }}</p>
      <section v-for="client in serviceKeys.clients" :key="client.id" class="flint-panel" :aria-label="client.name">
        <div class="flint-api-token-item">
          <div class="flint-api-token-item__main">
            <div class="flint-api-token-item__header">
              <h3>{{ client.name }}</h3>
              <Badge v-if="client.banned" tone="warning">{{ t('Access suspended') }}</Badge>
            </div>
            <code class="flint-api-token-item__owner" dir="ltr">{{ client.id }}</code>
            <div class="flint-api-token-chips">
              <span v-for="scope in client.scopes" :key="scope" class="flint-api-token-chip">{{ scope }}</span>
              <span v-if="!client.scopes.length" class="flint-field-hint">{{ t('No scopes') }}</span>
            </div>
          </div>
          <div class="flint-api-token-item__actions">
            <Button v-for="action in controller.clientActions(client)" :key="action" aria-haspopup="dialog"
              :variant="action === 'issue' ? 'primary' : 'secondary'" :aria-label="t(serviceActions[action]) + ' · ' + client.name"
              @click="controller.open(action, client)">{{ t(serviceActions[action]) }}</Button>
          </div>
        </div>
        <p v-if="!client.keys.length" class="flint-api-token-item flint-field-hint">{{ t('No service keys yet.') }}</p>
        <ul v-else class="flint-api-token-list">
          <li v-for="key in client.keys" :key="key.id" class="flint-api-token-item">
            <div class="flint-api-token-item__main">
              <div class="flint-api-token-item__header">
                <strong>{{ key.name }}</strong>
                <Badge v-if="key.revoked">{{ t('Key revoked') }}</Badge>
                <Badge v-else-if="key.pending" tone="warning">{{ t(key.pending.expired ? 'Rotation expired' : 'Rotation pending') }}</Badge>
              </div>
              <div class="flint-api-token-item__meta">
                <code dir="ltr">{{ key.id }}</code>
                <span>{{ t('Generation {number}', { number: key.generation }) }}</span>
                <time v-if="!key.revoked && key.pending" :datetime="key.pending.deadline">
                  {{ t('Deadline {time}', { time: monitorTime(key.pending.deadline, true, locale.language) }) }}
                </time>
              </div>
              <div class="flint-api-token-chips">
                <span v-for="scope in key.scopes" :key="scope" class="flint-api-token-chip">{{ scope }}</span>
                <span v-if="!key.scopes.length" class="flint-field-hint">{{ t('No scopes') }}</span>
              </div>
            </div>
            <div class="flint-api-token-item__actions">
              <Button v-for="action in controller.keyActions(client, key)" :key="action" aria-haspopup="dialog"
                :variant="action === 'revoke' ? 'danger' : 'secondary'" :aria-label="t(serviceActions[action]) + ' · ' + key.name"
                @click="controller.open(action, client, key)">{{ t(serviceActions[action]) }}</Button>
            </div>
          </li>
        </ul>
        <div v-if="client.nextKeysUrl" class="flint-api-token-item">
          <a class="flint-button flint-button-secondary" :href="client.nextKeysUrl"
            :aria-label="t('Next keys') + ' · ' + client.name">{{ t('Next keys') }}</a>
        </div>
      </section>
      <nav v-if="serviceKeys.backToClientsUrl || serviceKeys.nextUrl" class="flint-pagination" :aria-label="t('Pagination')">
        <a v-if="serviceKeys.backToClientsUrl" class="flint-button flint-button-secondary" :href="serviceKeys.backToClientsUrl">
          {{ t('Back to clients') }}
        </a>
        <a v-if="serviceKeys.nextUrl" class="flint-button flint-button-secondary" :href="serviceKeys.nextUrl">
          {{ t('Next clients') }}
        </a>
      </nav>
    </div>

    <Modal v-if="form" open :title="t(serviceActions[form.action])" @close="controller.close">
      <form class="flint-api-tokens flint-service-keys" autocomplete="off" method="post" :action="serviceKeys.url" @submit.prevent="submit">
        <strong v-if="form.client">{{ form.client.name }} · {{ form.client.id }}</strong>
        <strong v-if="form.key">{{ form.key.name }} · {{ form.key.id }}</strong>
        <p class="flint-field-hint">{{ t(form.description) }}</p>
        <div v-if="form.nameLabel" class="flint-field">
          <label for="service-name">{{ t(form.nameLabel) }}</label>
          <input id="service-name" name="name" required maxlength="256" :disabled="state.busy || state.refresh" />
        </div>
        <div v-if="form.withDays" class="flint-field">
          <label for="service-days">{{ t('Lifetime in days (1–{max})', { max: serviceKeys.maxDays }) }}</label>
          <input id="service-days" type="number" name="days" min="1" :max="serviceKeys.maxDays" required
            :defaultValue="Math.min(30, serviceKeys.maxDays)" :disabled="state.busy || state.refresh" />
        </div>
        <fieldset v-if="state.scopes?.length" class="flint-api-token-fieldset" :disabled="state.busy || state.refresh">
          <legend>{{ t('Scopes') }}</legend>
          <div class="flint-api-token-scopes">
            <label v-for="scope in state.scopes" :key="scope" class="flint-api-token-scope">
              <input type="checkbox" name="scopes" :value="scope" :defaultChecked="form.action === 'scopes' && form.client?.scopes.includes(scope)" />
              <span class="flint-api-token-scope__key">{{ scope }}</span>
            </label>
          </div>
        </fieldset>
        <p v-if="state.error" class="flint-field-error" role="alert">{{ t(state.error) }}</p>
        <div class="flint-actions">
          <Button v-if="state.refresh" @click="controller.close">{{ t('Refresh list') }}</Button>
          <template v-else>
            <Button type="submit" :variant="form.danger ? 'danger' : 'primary'" :loading="state.busy">
              {{ t(form.action === 'scopes' ? 'Save' : serviceActions[form.action]) }}
            </Button>
            <Button variant="secondary" :disabled="state.busy" @click="controller.close">{{ t('Cancel') }}</Button>
          </template>
        </div>
      </form>
    </Modal>
    <Modal v-if="state.token" open :title="t('Save your key now')" @close="controller.close">
      <div class="flint-api-tokens">
        <p>{{ t('This key is shown only once. Store it securely before closing.') }}</p>
        <code class="flint-api-token-secret" dir="ltr">{{ state.token }}</code>
        <p v-if="state.copied" role="status">{{ t('Key copied.') }}</p>
        <p v-if="state.error" class="flint-field-error" role="alert">{{ t(state.error) }}</p>
        <div class="flint-actions">
          <Button @click="controller.copy">{{ t('Copy key') }}</Button>
          <Button variant="secondary" @click="controller.close">{{ t('Close') }}</Button>
        </div>
      </div>
    </Modal>
  </SettingsFrame>
</template>
