<script setup lang="ts">
import { ref, shallowRef } from 'vue'
import { useDraftGuard, type PageProps } from '@gratiflow/flint-vue'
import { DataGrid } from '@gratiflow/flint-vue/datagrid'
import { attachment, columns, rename, rows, signOut, site, type DeskData, type DocumentState } from '../desk'

const { page, data } = defineProps<PageProps<DeskData>>()
const record = ref<DocumentState>(data.record)
const message = ref('')
const notes = ref('')
const draft = ref<string | null>(null)
const mode = ref('standard')
const decision = shallowRef<{ kind: string, finish: (allow: boolean) => void, fail: () => void }>()
const dirty = () => draft.value !== null && draft.value !== record.value.title
useDraftGuard(() => notes.value !== '')
const standard = useDraftGuard(() => dirty() && mode.value === 'standard')
const save = useDraftGuard(() => dirty() && mode.value === 'save', {
  revision: () => draft.value,
  save: () => rename(record.value.action, draft.value!,
    next => { record.value = next }, text => { message.value = text }),
})
const custom = useDraftGuard(() => dirty() && mode.value === 'custom', {
  revision: () => draft.value,
  beforeLeave: ({ kind }) => new Promise<boolean>((resolve, reject) => {
    decision.value = {
      kind,
      finish: allow => { decision.value = undefined; resolve(allow) },
      fail: () => { decision.value = undefined; reject(new Error('Decision failed')) },
    }
  }),
})

async function close() {
  const guard = mode.value === 'custom' ? custom : mode.value === 'save' ? save : standard
  if (await guard.requestLeave()) draft.value = null
}
</script>

<template>
  <h1>{{ page.title }}</h1>
  <button @click="async () => message = await attachment(data)">Read attachment</button>
  <button @click="async () => message = await site(data)">Check site</button>
  <button @click="async () => message = await signOut(data)">Sign out of site</button>
  <output aria-label="Result">{{ message }}</output>
  <label>Notes<input v-model="notes" /></label>
  <label>Exit rule<select v-model="mode" :disabled="draft !== null">
    <option value="standard">Discard</option><option value="save">Save</option><option value="custom">Custom</option>
  </select></label>
  <output aria-label="Writes">{{ record.writes }}</output>
  <DataGrid :columns="columns" :rows="rows(record.title)" empty-label="No documents"
    :on-action="() => { if (draft === null) draft = record.title }" />
  <aside v-if="draft !== null" aria-label="Title editor">
    <label>Document title<input v-model="draft" /></label>
    <button @click="close">Close editor</button>
  </aside>
  <fieldset v-if="decision">
    <legend>Allow {{ decision.kind }}?</legend>
    <button @click="decision.finish(false)">Keep draft</button>
    <button @click="decision.fail()">Fail decision</button>
    <button @click="decision.finish(true)">Allow exit</button>
  </fieldset>
</template>
