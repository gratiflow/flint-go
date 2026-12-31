<script setup lang="ts">
import { Contents, useWidget } from './widgetContext.ts'
import { router, usePage } from '@inertiajs/vue3'
import slots from 'virtual:flint-slots'
import { type Component, computed, defineAsyncComponent, onMounted, provide, ref, shallowRef, toRaw, watch } from 'vue'

import type { ListProps, ListRecord } from '../shared/contracts.ts'
import { feedbackWithin } from '../shared/feedback.ts'
import { createViewReporter } from '../shared/history.ts'
import { resourceInspection, type Inspection } from '../shared/inspector.ts'
import { formQuerySuffix } from '../shared/list.ts'
import { localizedTitle, recordCount } from '../shared/locale.ts'
import { openResourceForm, recordTitle, restoreListFocus } from '../shared/presentation.ts'
import { recordActionControls, type ActionControl } from '../shared/recordActions.ts'
import { isDialogBackdrop, viewedRecord, loadDetail, resolvedDetail, type DetailResult, recordDetailProps, recordDetailSlot, recordAttachmentsURL, loadRecordAttachments, loadRecordFileSizes, type RecordAttachments } from '../shared/recordDetail.ts'
import { recordLanguagesView } from '../shared/recordLanguages.ts'
import { rememberRecord } from '../shared/recordNavigation.ts'
import '../shared/list.css'
import '../shared/presentation.css'
import ActionButtons from './ActionButtons.vue'
import DetailLayout from './DetailLayout.vue'
import Icon from './Icon.vue'
import ImagePreview from './ImagePreview.vue'
import ListBulkActions from './ListBulkActions.vue'
import ListFeedback from './ListFeedback.vue'
import ListFilters from './ResourceListFilters.vue'
import ListFiltersButton from './ListFiltersButton.vue'
import ListHeaderActions from './ListHeaderActions.vue'
import ListPagination from './ListPagination.vue'
import ListResults from './ListResults.vue'
import ListSearch from './ResourceListSearch.vue'
import ListTable from './ListTable.vue'
import ListTools from './ListTools.vue'
import ListViews from './ListViews.vue'
import RecordDetailFields from './RecordDetailFields.vue'
import RecordLanguage from './RecordLanguage.vue'
import RepeaterPreview from './RepeaterPreview.vue'
import ResourceInspector from './ResourceInspector.vue'
import Shell from './Shell.vue'
import ShellSlots from './ShellSlots.vue'
import { inlineInspection } from './inspection.ts'
import { useLocale } from './locale.ts'
import { provideResourceList } from './resourceList.ts'

const ActionDialog = defineAsyncComponent(() => import('./ActionDialog.vue'))
const ImportDialog = defineAsyncComponent(() => import('./ImportDialog.vue'))
// Absent means paginated. Vue's implicit false would turn that into manual
// Load More and require per-chunk export grants on a regular page.
const props = withDefaults(defineProps<ListProps & { standalone?: boolean, override?: Component }>(), {
  gridAutoLoad: undefined,
})
const widget = useWidget()
const detailID = 'flint-list-record-title' + (widget ? '-' + widget.node.key : '')
const page = usePage()
onMounted(() => restoreListFocus(toRaw(props.resource)))
const formSuffix = computed(() => formQuerySuffix(props))
const readableDetail = computed(() => props.resource.fields.filter(field => field.read && !field.hideOnDetail))
const { locale, t } = useLocale()
const selectedLanguage = ref('')
const content = computed(() => recordLanguagesView(props.resource.fields, selectedLanguage.value, locale.value.language))
const contentLocale = computed({
  get: () => content.value.current,
  set: value => { selectedLanguage.value = value },
})
const inspection = computed(() =>
  resourceInspection(page.flash?.flintInspector as Inspection | undefined, props.resource.key, locale.value.language, t))
provide(inlineInspection, inspection)
const title = computed(() => localizedTitle(locale.value.language, widget?.node.title ? widget.node : props.resource))
const filtersOpen = ref(false)
const moreTools = ref(false)
const viewedID = ref<string>()
const { snapshot, store } = provideResourceList(props, () => locale.value.language, {
  content, viewedID, moreTools, view, previewImage,
})
const { actions, collection } = store
const state = computed(() => snapshot.value.state)
const importTrigger = computed(() => snapshot.value.importTrigger)
const collectionState = computed(() => snapshot.value.collectionState)
const collectionDialog = computed(() => snapshot.value.collectionDialog)
function closeImport(refresh: boolean) {
  store.setImportTrigger()
  if (refresh) void actions.refresh(props, false)
}

const reportView = createViewReporter()
const detailSource = computed(() => viewedRecord(props, viewedID.value))
const detailResult = shallowRef<DetailResult>()
const detailAttempt = ref(0)
const viewed = computed(() => resolvedDetail(detailSource.value, detailResult.value))
const shownRecord = computed(() => content.value.detail(viewed.value))
watch([detailSource, detailAttempt], ([row], _, onCleanup) => {
  detailResult.value = undefined
  if (!row?.detailUrl) return
  const request = new AbortController()
  onCleanup(() => request.abort())
  void loadDetail(row, request.signal).then(data => {
    if (!request.signal.aborted) detailResult.value = data
  })
})
function retryDetail() {
  if (detailResult.value?.refresh) {
    dialog.value?.close()
    void actions.refresh(props, false)
  } else detailAttempt.value++
}
const fileSizes = shallowRef<{ row: ListRecord, sizes: Record<string, number> }>()
const dialog = ref<HTMLDialogElement | null>(null)
let backdrop = false
const detail = computed(() => slots[recordDetailSlot(props.resource.key)] as Component | undefined)
watch([viewed, detail], ([row, customDetail], _, onCleanup) => {
  if (customDetail || !row?.fileInfo) return
  const request = new AbortController()
  onCleanup(() => request.abort())
  void loadRecordFileSizes(row, request.signal, props.resource.fields).then(sizes => {
    if (!request.signal.aborted) fileSizes.value = { row, sizes }
  })
})
const attachments = shallowRef<RecordAttachments | null>(null)
const attachmentsLink = computed(() => viewed.value && !detail.value && props.detailAttachments
  ? recordAttachmentsURL(props.resource.collectionUrl ?? props.resource.url, viewed.value.id) : '')
watch([attachmentsLink, viewed], ([link], _, onCleanup) => {
  attachments.value = null
  if (!link) return
  const request = new AbortController()
  onCleanup(() => request.abort())
  void loadRecordAttachments(link, request.signal).then(result => {
    if (!request.signal.aborted) attachments.value = result
  })
})
const gallery = computed(() => attachments.value?.link === attachmentsLink.value ? attachments.value : null)
function dismissBackdrop(event: MouseEvent) {
  const dismiss = backdrop && isDialogBackdrop(event)
  backdrop = false
  if (dismiss) dialog.value?.close()
}
function closeDetail() {
  // Ignore a queued close from the previous opening of this dialog.
  if (dialog.value?.open) return
  backdrop = false
  viewedID.value = undefined
}
const imagePreview = ref<InstanceType<typeof ImagePreview>>()
function previewImage(label: string, fullSize?: string) {
  return { label: t('Open image: {name}', { name: label }), open: (src: string, alt: string) => imagePreview.value?.show(fullSize || src, alt) }
}

onMounted(() => { if (props.openRecord) view(props.openRecord) })
watch(() => props.openRecord?.id, () => { if (props.openRecord) view(props.openRecord) })
watch([detailSource, viewed], ([row, record]) => {
  if (record || !row) reportView(record)
})
watch(() => detailSource.value?.id, (id, _, cleanup) => {
  if (!id || !dialog.value) return dialog.value?.close()
  const restore = feedbackWithin(dialog.value)
  if (restore) cleanup(restore)
})

function startAction(control: ActionControl, trigger: HTMLElement) {
  snapshot.value.actionCommand(control).run(trigger)
}
function view(row: ListRecord) {
  void rememberRecord(props, props.resource.key, row.id)
  detailResult.value = undefined
  if (row.detailUrl) detailAttempt.value++
  viewedID.value = row.id
  dialog.value?.showModal()
}
const rowClickMode = computed(() => props.resource.presentation?.rowClick)
</script>

<template>
  <component :is="!standalone || widget ? Contents : Shell" v-bind="!standalone || widget ? {} : { ...props, title, active: resource.url }">
    <header class="flint-heading">
      <div class="flint-list-title">
        <component :is="widget || !standalone ? 'h2' : 'h1'" :tabindex="resource.presentation?.tooltip ? 0 : -1" :data-flint-tooltip="resource.presentation?.tooltip && t(resource.presentation.tooltip)" data-flint-list-heading>{{ title }}</component>
        <span v-if="total >= 0" class="flint-list-total" :title="recordCount(locale.language, total)">{{ total.toLocaleString(locale.language) }}</span>
        <RecordLanguage v-model="contentLocale" :locales="content.locales" :disabled="snapshot.editingCells > 0" />
        <ResourceInspector v-if="inspection?.header" :report="inspection" position="header" />
      </div>
      <slot name="header" />
      <ListHeaderActions v-if="!$slots.default" />
    </header>
    <ShellSlots :entries="props.slots?.['resource.index.before']" :props="{ ...props, resource }" />
    <section class="flint-panel flint-list" :data-compact-actions="resource.compactActions || undefined" :aria-label="title">
      <span v-if="snapshot.pendingRefresh" class="flint-widget-pending" role="status">{{ t('Changes available') }}</span>
      <div v-if="snapshot.requiredFilters.length || snapshot.scopeHint" class="flint-widget-scope">
        <div v-if="snapshot.requiredFilters.length" class="flint-widget-required">
          <span v-for="{ key, label, value } in snapshot.requiredFilters" :key="key">
            <Icon name="lock" /><span>{{ label }}: <strong>{{ value }}</strong></span>
          </span>
        </div>
        <p v-if="snapshot.scopeHint" class="flint-field-hint">{{ snapshot.scopeHint }}</p>
      </div>
      <ListFeedback />
      <slot v-if="$slots.default" />
      <component v-else :is="override || Contents" :widget="widget?.node">
        <div class="flint-list-toolbar" :data-tools-open="moreTools || undefined">
          <ListSearch v-if="!widget?.node.disabledTools?.includes('search')" />
          <ListFiltersButton v-if="!widget?.node.disabledTools?.includes('filters') && snapshot.result.filterFields.length" :open="filtersOpen"
            :count="snapshot.result.filterCount" @toggle="filtersOpen = !filtersOpen" />
          <ListViews />
          <ListTools />
        </div>
        <ListFilters v-if="!widget?.node.disabledTools?.includes('filters')" :open="filtersOpen" />
        <ListBulkActions />
        <ListResults><ListTable /></ListResults>
        <ListPagination />
      </component>
      <ResourceInspector v-if="inspection?.footer" :report="inspection" position="footer" />
    </section>
    <ShellSlots :entries="props.slots?.['resource.index.after']" :props="{ ...props, resource }" />
    <dialog ref="dialog" :data-surface="resource.presentation?.view || (rowClickMode === 'drawer' ? 'drawer' : undefined)" :data-size="resource.presentation?.viewLayout?.size" class="flint-list-dialog flint-record-detail" :aria-labelledby="detailID"
            @pointerdown="backdrop = $event.button === 0 && isDialogBackdrop($event)" @click="dismissBackdrop" @close="closeDetail">
      <header>
        <div>
          <p class="flint-record-detail-context">{{ title }}<span v-if="viewed"> #{{ viewed.id }}</span></p>
          <h2 :id="detailID">{{ recordTitle(resource, shownRecord) ?? t('View record') }}</h2>
          <RecordLanguage v-model="contentLocale" :locales="content.locales" :disabled="snapshot.editingCells > 0" />
        </div>
        <button class="flint-list-action" type="button" :aria-label="t('Close')" :title="t('Close')" @click="dialog?.close()">
          <Icon name="close" />
        </button>
      </header>
      <template v-if="detailSource && !viewed">
        <p v-if="detailResult?.source !== detailSource" role="status">{{ t('Loading…') }}</p>
        <div v-else role="alert">
          <p>{{ t(detailResult.refresh ? 'Refresh the list before continuing.' : 'Could not load the record.') }}</p>
          <button type="button" class="flint-button" @click="retryDetail">{{ t(detailResult.refresh ? 'Refresh list' : 'Retry') }}</button>
        </div>
      </template>
      <component :is="detail" v-if="shownRecord && detail" :key="shownRecord.id" v-bind="recordDetailProps(shownRecord, readableDetail)" />
      <DetailLayout v-else-if="viewed && shownRecord" :key="viewed.id" :layout="resource.presentation?.viewLayout" :relations-url="viewed.relationsUrl"
                    :fields="readableDetail" :history-url="viewed.historyUrl" :refresh-record="() => actions.refresh(props, false)" v-slot="{ group }">
        <RecordDetailFields :resource="resource" :viewed="viewed" :shown-record="shownRecord" :fields="group.fields"
                            :columns="group.columns" :file-sizes="fileSizes?.row === viewed ? fileSizes.sizes : undefined"
                            :preview-image="previewImage" />
      </DetailLayout>
      <RepeaterPreview v-if="!detail && viewed?.repeaterUrl"
                       :key="`repeaters-${viewed.id}:${viewed.revision}`" :url="viewed.repeaterUrl" />
      <section v-if="attachmentsLink" class="flint-record-attachments" :aria-label="t('Attachments')">
        <h3>{{ t('Attachments') }}</h3>
        <p v-if="!gallery" role="status">{{ t('Loading attachments…') }}</p>
        <p v-else-if="gallery.failed" role="status">{{ t('Could not load attachments.') }}</p>
        <p v-else-if="!gallery.items.length">{{ t('No media attachments.') }}</p>
        <ul v-else>
          <li v-for="item in gallery.items" :key="item.id">
            <video v-if="item.kind === 'video'" :src="item.url" controls playsinline preload="none" :aria-label="item.label" />
            <a v-else-if="item.kind === 'file'" :href="item.url" download>{{ item.label }}</a>
            <a v-else-if="item.openInNewTab === true" :href="item.url" target="_blank" rel="noopener"
              :aria-label="t('Open image: {name}', { name: item.label })">
              <img :src="item.url" :alt="item.label" loading="lazy" />
            </a>
            <button v-else type="button" aria-haspopup="dialog" :aria-label="t('Open image: {name}', { name: item.label })"
              @click="imagePreview?.show(item.url, item.label)">
              <img :src="item.url" :alt="item.label" loading="lazy" />
            </button>
            <span v-if="item.kind !== 'file'">{{ item.label }}</span>
          </li>
        </ul>
      </section>
      <ShellSlots v-if="viewed" :entries="props.slots?.['resource.detail']" :props="{ ...props, resource, record: viewed }" />
      <footer v-if="viewed && (viewed.editUrl || viewed.recordActions?.length)" class="flint-detail-actions">
        <ActionButtons :controls="recordActionControls(snapshot.catalog, viewed, locale.language)" :blocked="snapshot.locked" @start="startAction" />
        <a v-if="viewed.editUrl" class="flint-button" :href="viewed.editUrl + formSuffix"
           @click="openResourceForm($event, router, props, locale.language, viewed)">
          <Icon name="pencil" />{{ t('Edit') }}
        </a>
      </footer>
    </dialog>
    <ImportDialog v-if="importTrigger && importPreviewUrl && importFormats?.length" :key="importPreviewUrl"
      :trigger="importTrigger" :url="importPreviewUrl" :queue-url="importQueueUrl" :formats="importFormats" :max-bytes="importMaxBytes"
      :apply-url="importApplyUrl" @close="closeImport" />
    <ActionDialog v-if="state.actionForm" :draft="state.actionForm" :busy="state.busy" @cancel="actions.cancelAction"
                  @change="actions.changeActionField" @submit="actions.submitAction(props)" />
    <ActionDialog v-if="collectionState.draft && !collectionState.hidden && collectionDialog" :draft="collectionState.draft"
      :busy="collectionDialog.locked" :collection="collectionDialog" @select="collection.select" @cancel="collection.cancel"
      @change="collection.change" @submit="store.submitCollection()" />
    <ImagePreview ref="imagePreview" />
  </component>
</template>
