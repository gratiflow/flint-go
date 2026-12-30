<script setup lang="ts">
import { computed, inject, onBeforeUnmount, ref, watch } from 'vue'

import type { GalleryState } from '../shared/contracts.ts'
import { canSaveGallery, createGalleryDraftEditor, type GalleryEditorOptions } from '../shared/galleryEditor.ts'
import '../shared/galleryEditor.css'
import Alert from './Alert.vue'
import Badge from './Badge.vue'
import Button from './Button.vue'
import type { DraftScope } from '../shared/editorGuard.ts'
import { formDraftGroup, useDraftGuard } from './composables.ts'
import { useLocale } from './locale.ts'

const props = defineProps<{
  id: string
  label: string
  gallery: GalleryState
  disabled?: boolean
  options?: GalleryEditorOptions
}>()

const emit = defineEmits<{ saved: [gallery: GalleryState] }>()
const { t } = useLocale()
const fileInputRef = ref<HTMLInputElement | null>(null)
const validationRef = ref<HTMLSpanElement | null>(null)
const dragIndex = ref<number | null>(null)
const dropActive = ref(false)

const draftGroup = inject(formDraftGroup, undefined)
const controller = createGalleryDraftEditor(props.gallery, {
  ...props.options,
  onSaved: next => {
    props.options?.onSaved?.(next)
    emit('saved', next)
  },
}, draftGroup)
const state = ref(controller.getState())
const locked = computed(() => props.disabled || state.value.write.busy)
const guard: DraftScope = {
  draftGroup,
  get save() { return props.disabled ? undefined : controller.saveForLeave },
  revision: controller.getState,
}
useDraftGuard(() => state.value.dirty || state.value.write.busy, guard)
const stopSub = controller.subscribe(() => {
  state.value = controller.getState()
})
watch(() => state.value.write.validation, () => validationRef.value?.focus(), { flush: 'post' })

watch(() => props.gallery, next => {
  controller.syncProp(next)
})

onBeforeUnmount(() => {
  stopSub()
  controller.dispose()
})

const activeCount = computed(() => state.value.items.filter(item => !item.removed).length)
const acceptAttr = computed(() => state.value.upload?.mediaTypes?.join(','))

function onDropFiles(event: DragEvent) {
  event.preventDefault()
  dropActive.value = false
  if (!locked.value && event.dataTransfer?.files?.length) {
    controller.addFiles(event.dataTransfer.files)
  }
}

function onFileChange(event: Event) {
  const input = event.target as HTMLInputElement
  if (!locked.value && input.files?.length) {
    controller.addFiles(input.files)
    input.value = ''
  }
}

function onDropCard(index: number, event: DragEvent) {
  event.preventDefault()
  if (!locked.value && dragIndex.value !== null) {
    controller.moveItem(dragIndex.value, index)
    dragIndex.value = null
  }
}
</script>

<template>
  <fieldset class="flint-gallery-editor" :disabled="locked" :data-gallery-editor="state.field" :aria-label="label">
    <div class="flint-gallery-toolbar">
      <div class="flint-gallery-actions">
        <Badge tone="neutral">{{ t('Items: {count}', { count: activeCount }) }}</Badge>
        <Badge v-if="state.maxItems > 0" tone="neutral">{{ activeCount }} / {{ state.maxItems }}</Badge>
      </div>
      <div v-if="state.canSave" class="flint-gallery-actions">
        <Button v-if="state.dirty" variant="secondary" :disabled="state.write.busy" @click="controller.discard()">
          {{ t('Discard changes') }}
        </Button>
        <Button
          :disabled="!canSaveGallery(state)"
          :data-gallery-save="state.field"
          @click="controller.save()"
        >
          {{ state.write.busy ? t('Saving...') : t('Save gallery') }}
        </Button>
      </div>
    </div>

    <Alert v-if="state.write.phase === 'conflict' || state.conflictCurrent" tone="warning" :title="t('This gallery changed since you opened it.')">
      <p>{{ t('Reload the latest gallery before saving again.') }}</p>
      <Button variant="secondary" @click="controller.reload()">{{ t('Reload gallery') }}</Button>
    </Alert>

    <Alert v-if="state.write.message && state.write.phase !== 'conflict'" tone="danger">
      <span ref="validationRef" tabindex="-1">{{ t(state.write.message) }}</span>
    </Alert>

    <div
      v-if="state.canUpload && activeCount < state.maxItems"
      class="flint-gallery-dropzone"
      :data-drag-over="dropActive ? 'true' : undefined"
      @dragover.prevent="dropActive = !locked"
      @dragleave="dropActive = false"
      @drop="onDropFiles"
    >
      <span>{{ t('Drop files here or choose files to upload.') }}</span>
      <input
        :id="id"
        ref="fileInputRef"
        type="file"
        multiple
        :accept="acceptAttr"
        hidden
        @change="onFileChange"
      >
      <Button variant="secondary" :data-gallery-add="state.field" @click="fileInputRef?.click()">
        {{ t('Add files') }}
      </Button>
    </div>

    <p v-if="state.items.length === 0" class="flint-gallery-empty">{{ t('No gallery items yet.') }}</p>

    <ol v-else class="flint-gallery-grid" :data-gallery-list="state.field">
      <li
        v-for="(item, index) in state.items"
        :key="item.uid"
        class="flint-gallery-card"
        :data-gallery-item="item.id ?? item.uid"
        :data-status="item.status"
        :data-cover="state.allowCover && !item.removed && state.coverUid === item.uid ? 'true' : undefined"
        :data-removed="item.removed ? 'true' : undefined"
        :draggable="!locked && state.canSave && !item.removed"
        @dragstart="dragIndex = locked ? null : index"
        @dragover="!locked && dragIndex !== null && state.canSave && $event.preventDefault()"
        @drop="onDropCard(index, $event)"
        @dragend="dragIndex = null"
      >
        <div class="flint-gallery-media">
          <img v-if="item.kind === 'image' && item.previewUrl" :src="item.previewUrl" :alt="item.label">
          <video v-else-if="item.kind === 'video' && item.previewUrl" :src="item.previewUrl" controls preload="metadata" />
          <span v-else>{{ item.label }}</span>
        </div>

        <div class="flint-gallery-meta">
          <span class="flint-gallery-name" :title="item.label">{{ item.label }}</span>
          <div class="flint-gallery-badges">
            <Badge v-if="state.allowCover && !item.removed && state.coverUid === item.uid" tone="info">{{ t('Cover') }}</Badge>
            <Badge v-if="item.status === 'uploading'" tone="warning">{{ t('Uploading...') }}</Badge>
            <Badge v-if="item.status === 'staged'" tone="warning">{{ t('Uploaded, unsaved') }}</Badge>
            <Badge v-if="item.status === 'failed'" tone="danger">{{ t('Upload failed') }}</Badge>
            <Badge v-if="item.removed" tone="danger">{{ t('Marked for removal') }}</Badge>
          </div>
          <p v-if="item.error" class="flint-field-error" role="alert">{{ t(item.error) }}</p>
        </div>

        <div v-if="state.canSave" class="flint-gallery-controls">
          <Button v-if="item.status === 'failed'" variant="secondary" :data-gallery-retry="item.uid" @click="controller.retryUpload(item.uid)">
            {{ t('Retry') }}
          </Button>
          <template v-if="!item.removed">
            <Button
              variant="secondary"
              :disabled="index === 0"
              :aria-label="t('Move {name} earlier', { name: item.label })"
              :data-gallery-earlier="item.id ?? item.uid"
              @click="controller.moveItem(index, index - 1)"
            >
              ←
            </Button>
            <Button
              variant="secondary"
              :disabled="index === state.items.length - 1"
              :aria-label="t('Move {name} later', { name: item.label })"
              :data-gallery-later="item.id ?? item.uid"
              @click="controller.moveItem(index, index + 1)"
            >
              →
            </Button>
            <Button
              v-if="state.allowCover && state.coverUid !== item.uid && item.status !== 'failed'"
              variant="secondary"
              :data-gallery-cover="item.id ?? item.uid"
              @click="controller.setCover(item.uid)"
            >
              {{ t('Set as cover') }}
            </Button>
          </template>
          <Button
            v-if="item.status !== 'saved' || state.canDelete"
            :variant="item.removed ? 'secondary' : 'danger'"
            :data-gallery-remove="item.id ?? item.uid"
            @click="controller.toggleRemove(item.uid)"
          >
            {{ item.removed ? t('Undo remove') : t('Remove') }}
          </Button>
        </div>
      </li>
    </ol>

    <p class="flint-sr-only" role="status" aria-live="polite">{{ state.announcement }}</p>
  </fieldset>
</template>
