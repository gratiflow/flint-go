<script setup lang="ts">
import { h, ref, type VNodeChild } from 'vue'
import { Form, type FieldRenderers, type FormValues } from '@gratiflow/flint-vue-components/form'
import { DataGrid, type GridRenderers } from '@gratiflow/flint-vue-components/datagrid'
import { fields, grid } from './tasks'

const controls: FieldRenderers<VNodeChild> = {
  title: ({ attrs, field, edit }) => h('input', { ...attrs, type: 'search', value: field.value,
    onInput: (event: Event) => edit(event.currentTarget as HTMLInputElement) }),
}
const renderers: GridRenderers<typeof grid.rows[number], VNodeChild> = {
  cellRenderers: { status: ({ row }) => h('strong', 'Status · ' + row.values.status) },
  actionRenderers: { finish: ({ attrs }) => h('button', attrs, 'Complete task') },
}

const values = ref<FormValues>({ title: '', urgent: false })
const error = ref('')
const result = ref('')
const custom = ref(true)
const busy = ref(false)
</script>

<template>
  <button @click="custom = !custom">Toggle renderers</button>
  <button @click="busy = !busy">Toggle busy</button>
  <Form :fields="fields" :values="values" :errors="{ title: error }" :disabled="busy"
        :field-renderers="custom ? controls : undefined"
        @change="(key, value) => values[key] = value"
        @submit="error = String(values.title).trim() ? '' : 'Enter a title'">
    <button type="submit">Save</button>
  </Form>
  <DataGrid v-bind="{ ...grid, ...(custom ? renderers : {}) }" :busy="busy"
            :on-action="(row, action) => result = action.key + ':' + row.id" />
  <output>{{ result }}</output>
</template>
