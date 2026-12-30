<script setup lang="ts">
import { ref } from 'vue'
import {
  ListBulkActions, ListCell, ListFilters, ListHeaderActions, ListPagination, ListResults, ListRowActions,
  ListRowSelect, ListSearch, ListTable, ListTools, ListViews, useResourceList,
} from '@gratiflow/flint-vue'

const list = useResourceList()
const cards = ref(false)
</script>

<template>
  <header><ListSearch /><ListHeaderActions /></header>
  <aside><ListFilters /></aside>
  <section aria-label="Order desk">
    <ListViews /><ListTools /><ListBulkActions />
    <button type="button" :disabled="list.editingCell" @click="cards = !cards">{{ cards ? 'Show table' : 'Show cards' }}</button>
    <button v-if="cards && list.rows.some(list.selection.canSelect)" type="button"
      @click="list.selection.selectLoaded()">Select loaded orders</button>
    <output aria-label="Selected orders">{{ list.selection.count }}</output>
    <ListResults>
      <template v-if="cards">
        <article v-for="row in list.rows" :key="row.id" :aria-label="'Order ' + row.id">
          <ListRowSelect :row="row" />
          <strong><ListCell :row="row" field="name" read-only /></strong>
          <span aria-label="Order amount"><ListCell :row="row" field="amount" /></span>
          <dl>
            <div v-for="field in list.visibleFields" :key="field.key">
              <dt>{{ field.label }}</dt>
              <dd><ListCell :row="row" :field="field.key" /></dd>
            </div>
          </dl>
          <ListRowActions :row="row" />
        </article>
      </template>
      <ListTable v-else />
    </ListResults>
    <ListPagination />
  </section>
</template>
