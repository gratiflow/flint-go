<script setup lang="ts">
import { computed, ref, shallowRef } from 'vue'

import {
  groupSelection, permissionGroups, permissionTemplates, selectedChoices, visibleChoices, withChoices,
} from '../shared/accessPermissions.ts'
import { useLocale } from './locale.ts'

const props = defineProps<{ permissions: string[]; saved: string[] }>()
const emit = defineEmits<{ selectTemplate: [] }>()
const { t } = useLocale()
const selected = shallowRef(selectedChoices(props.permissions, props.saved))
const search = ref('')
const templates = computed(() => permissionTemplates(props.permissions, t))
const groups = computed(() => permissionGroups(props.permissions, t).map(group => ({
  group, visible: visibleChoices(group, search.value), ...groupSelection(group, selected.value),
})).filter(({ visible }) => visible.length))

function toggle(keys: string[], event: Event) {
  selected.value = withChoices(selected.value, keys, (event.currentTarget as HTMLInputElement).checked)
}

function applyTemplate(keys: string[]) {
  selected.value = new Set(keys)
  emit('selectTemplate')
}
</script>

<template>
  <fieldset class="flint-permissions">
    <legend>{{ t('Permissions') }}</legend>
    <template v-if="permissions.length">
      <div v-if="templates.length > 0" class="flint-permission-templates" role="group" :aria-label="t('Permission templates')">
        <span class="flint-permission-templates-label">{{ t('Templates') }}:</span>
        <button v-for="tpl in templates" :key="tpl.id" type="button" class="flint-button flint-button-secondary flint-button-sm"
          @click="applyTemplate(tpl.keys)">{{ tpl.label }}</button>
        <button v-if="selected.size > 0" type="button" class="flint-button flint-button-secondary flint-button-sm"
          @click="applyTemplate([])">{{ t('Clear') }}</button>
      </div>
      <div class="flint-permissions-toolbar">
        <div class="flint-field">
          <label for="access-permission-search">{{ t('Find a permission') }}</label>
          <input id="access-permission-search" v-model="search" type="search" @keydown.enter.prevent />
        </div>
        <span role="status" class="flint-permission-total">{{ t('{selected} of {total} selected', { selected: selected.size, total: permissions.length }) }}</span>
      </div>
      <p v-if="!groups.length">{{ t('No matching permissions. Your selection is unchanged.') }}</p>
      <small v-if="groups.some(({ group, visible }) => group.choices.length !== visible.length)">{{ t('Clear the search to select an entire group.') }}</small>
      <div v-for="{ group, visible, count, state } in groups" :key="group.key" class="flint-permission-group" :data-selection="state">
        <div class="flint-permission-header">
          <label>
            <input type="checkbox" :checked="state === 'all'" :indeterminate.prop="state === 'partial'"
              :disabled="visible.length !== group.choices.length" @change="toggle(group.choices.map(c => c.key), $event)" />
            <strong>{{ group.label }}</strong>
          </label>
          <span class="flint-permission-count">{{ t('{selected} of {total} selected', { selected: count, total: group.choices.length }) }}</span>
        </div>
        <div class="flint-permission-choices">
          <label v-for="{ key, label } in visible" :key="key">
            <input type="checkbox" :checked="selected.has(key)" @change="toggle([key], $event)" />
            <span>{{ label }}<code>{{ key }}</code></span>
          </label>
        </div>
      </div>
    </template>
    <p v-else>{{ t('No permissions.') }}</p>
    <input v-for="key in selected" :key="key" type="hidden" name="permission" :value="key" />
  </fieldset>
</template>
