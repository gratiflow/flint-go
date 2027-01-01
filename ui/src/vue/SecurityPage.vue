<script setup lang="ts">
import { computed, useTemplateRef, watchPostEffect } from 'vue'

import { mountSecurityDocument, type AccountSecurityView } from '../shared/accountSecurity.ts'
import type { Localized, ShellProps } from '../shared/contracts.ts'
import { csrfToken } from '../shared/csrf.ts'
import { localized } from '../shared/locale.ts'
import '../shared/security.css'
import { useLocale } from './locale.ts'
import SettingsFrame from './SettingsFrame.vue'

const props = defineProps<ShellProps & {
  accountSecurity: AccountSecurityView, accountSecurityMessages?: Localized, accountSection?: string
}>()
const { locale } = useLocale()
const message = computed(() => localized(locale.value.language, props.accountSecurity.message ?? '', props.accountSecurityMessages))

const content = useTemplateRef<HTMLElement>('content')
watchPostEffect(cleanup => {
  if (props.accountSecurity && window.location.hash === '#confirm-email') document.getElementById('confirm-email')?.scrollIntoView()
  if (content.value) cleanup(mountSecurityDocument(content.value))
})
</script>

<template>
  <SettingsFrame v-bind="props" :title="accountSecurity.title || (accountSection === 'account' ? 'Account' : 'Security')"
                 :account-section="accountSecurity.activeSettingsUrl ? undefined : (accountSection ?? 'security')"
                 :active-settings-url="accountSecurity.activeSettingsUrl">
    <section ref="content" class="flint-security-content" aria-labelledby="flint-settings-section">
      <div class="security-account">
        <p v-if="message" class="security-message" role="status">{{ message }}</p>
        <p v-if="accountSecurity.lockedMessage" class="security-message">{{ accountSecurity.lockedMessage }}
          <a :href="accountSecurity.loginUrl">{{ accountSecurity.loginLabel }}</a>
        </p>
        <section v-for="section in accountSecurity.sections" :key="section.id" class="security-section" :aria-labelledby="section.id">
          <h2 :id="section.id">{{ section.title }}</h2>
          <p v-for="(paragraph, index) in section.text" :key="paragraph"
             :class="{ 'security-current-email': section.id === 'security-email-heading' && index === 0 }">{{ paragraph }}</p>
          <div v-if="section.links?.length" class="security-links">
            <a v-for="link in section.links" :key="link.url + link.label" class="flint-button security-action"
               :class="{ 'flint-button-secondary': link.secondary }" :href="link.url">{{ link.label }}</a>
          </div>
          <form v-if="section.buttons?.length" class="security-form" method="post" :action="accountSecurity.action" :aria-labelledby="section.id">
            <input type="hidden" name="_token" :value="csrfToken()" autocomplete="off">
            <template v-for="input in section.inputs" :key="input.name">
              <label>{{ input.label }}
                <input :name="input.name" :type="input.type" :autocomplete="input.autocomplete" :inputmode="input.inputMode"
                       :aria-describedby="input.hint ? `${section.id}-${input.name}-hint` : undefined"
                       :minlength="input.min" :maxlength="input.max" required>
              </label>
              <small v-if="input.hint" class="auth-field-hint" :id="`${section.id}-${input.name}-hint`">{{ input.hint }}</small>
            </template>
            <div class="security-actions">
              <button v-for="button in section.buttons" :key="button.action" type="submit" class="security-action"
                      :class="{ 'security-action--secondary': button.secondary }" name="action" :value="button.action">{{ button.label }}</button>
            </div>
          </form>
        </section>
      </div>
    </section>
  </SettingsFrame>
</template>
