<script setup lang="ts">
import { computed, ref } from 'vue'
import { Link } from '@inertiajs/vue3'
import {
  Button, PageHeader, Panel, SectionEditor, notify, panelRequest, readGridWorkspace, saveGridWorkspace,
  useCommandEditor, useDraftGuard, useTusUpload, type PageProps, type SectionDescriptor, type SectionForm,
} from '@gratiflow/flint-vue'
import { DataGrid, type GridLayout } from '@gratiflow/flint-vue/datagrid'
import {
  columns, materialLabels, materials, materialUpload, publication, sections, updateSession,
  type Attachment, type Material, type TrainingData,
} from './trainingSchedule'

const props = defineProps<PageProps<TrainingData<SectionForm>>>()
const { target, gridKey } = props.data
const source = { workspace: props.workspace }
const layout = ref<GridLayout>(readGridWorkspace(source, gridKey)?.layout ?? {})
const rows = ref(props.data.rows)
const { state, preview, confirm, reset } = useCommandEditor({}, publication(panelRequest, target))
const labels = computed(() => materialLabels(props.locale))
const attachments = ref<Partial<Record<Material, Attachment>>>({})
const options = (kind: Material) => () => materialUpload(kind, props.workspace?.scope, props.data.target, panelRequest,
  result => { attachments.value[kind] = result })
const uploads = { handout: useTusUpload(options('handout')), recording: useTusUpload(options('recording')) }
const fields = computed(() => materials.map(kind => {
  const { state, ...actions } = uploads[kind]
  return { kind, ...actions, ...state.value, attachment: state.value.status && attachments.value[kind] }
}))
useDraftGuard(() => state.value.busy || state.value.dirty)

function choose(kind: Material, event: Event) {
  const input = event.target as HTMLInputElement
  const file = input.files?.[0]
  input.value = ''
  if (!file) return
  delete attachments.value[kind]
  void uploads[kind].start(file)
}

function syncRow(section: SectionDescriptor) {
  if (target) rows.value = updateSession(rows.value, target.id, section.values)
}

async function saveLayout() {
  try {
    await saveGridWorkspace(source, gridKey, { ...readGridWorkspace(source, gridKey), layout: layout.value })
    notify({ type: 'success', message: 'Schedule layout saved.' })
  } catch (error) {
    notify({ type: 'error', message: String(error) })
  }
}
</script>

<template>
  <PageHeader :title="page.title" />
  <Panel>
    <DataGrid label="Schedule" empty-label="No sessions" :columns="columns" :layout="layout" :on-layout-change="value => layout = value"
      :rows="target && state.applied ? updateSession(rows, target.id, { status: 'Published' }) : rows">
      <template #actions="{ row }"><Link :href="row.href">Edit</Link></template>
    </DataGrid>
    <Button variant="secondary" @click="saveLayout">Save schedule layout</Button>
  </Panel>
  <template v-if="target">
    <Panel v-if="target.handouts" :title="labels.panel">
      <fieldset v-for="upload in fields" :key="upload.kind">
        <legend>{{ labels[upload.kind] }}</legend>
        <input :aria-label="labels[upload.kind]" type="file" :disabled="upload.uploading || upload.paused" @change="choose(upload.kind, $event)" />
        <progress v-if="upload.status" :aria-label="labels.progress + ' ' + labels[upload.kind]" :value="upload.status.percent" max="100" />
        <Button v-if="upload.uploading" @click="upload.pause()">{{ labels.pause }}</Button>
        <Button v-if="upload.paused" @click="upload.resume()">{{ labels.resume }}</Button>
        <Button v-if="upload.paused || upload.uploading" variant="secondary" @click="upload.cancel()">{{ labels.cancel }}</Button>
        <output>{{ upload.attachment && labels.attachment(upload.kind, upload.attachment.status) }}</output>
        <p v-if="upload.receipt" role="status">{{ upload.kind === 'handout' ? labels.complete : labels.transfer }}</p>
        <Button v-if="upload.receipt && upload.attachment?.check" @click="upload.attachment.check()">{{ labels.check }}</Button>
        <p v-if="upload.error" role="alert">{{ labels.error }}</p>
      </fieldset>
    </Panel>
    <SectionEditor v-for="{ key, save } in sections" :key="key" :section="target.sections[key]"
      :save-label="save" @saved="syncRow" @rebased="syncRow" />
    <Panel>
      <h2>Publication</h2>
      <p v-if="state.message" role="alert">{{ state.message }}</p>
      <p v-if="state.applied" role="status">Session published.</p>
      <template v-else-if="state.confirmation">
        <p>{{ state.confirmation.summary }}</p>
        <div class="flint-actions">
          <Button @click="confirm()">Confirm publication</Button>
          <Button variant="secondary" @click="reset()">Cancel</Button>
        </div>
      </template>
      <Button v-else :loading="state.busy" :disabled="!state.canPreview" @click="preview()">Preview publication</Button>
    </Panel>
  </template>
</template>
