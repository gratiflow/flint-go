<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { appendRetryNonce, resolveMediaKind, type MediaPreviewProps } from '../shared/mediaPreview.ts'
import { useLocale } from './locale.ts'
import '../shared/mediaPreview.css'

const props = withDefaults(defineProps<MediaPreviewProps>(), {
  alt: '',
  downloadable: false,
})

const { t } = useLocale()
const activeSrc = ref(props.src)
const attempt = ref(0)
const failed = ref(false)
const retrying = ref(false)

watch(() => props.src, next => {
  activeSrc.value = next
  attempt.value = 0
  failed.value = false
})

const resolvedKind = computed(() => resolveMediaKind({ kind: props.kind, mime: props.mime, src: activeSrc.value }))
const effectiveSrc = computed(() => attempt.value > 0 ? appendRetryNonce(activeSrc.value, attempt.value) : activeSrc.value)

async function retry() {
  retrying.value = true
  failed.value = false
  try {
    if (props.onRefreshSrc) {
      const refreshed = await props.onRefreshSrc()
      if (refreshed) {
        activeSrc.value = refreshed
        attempt.value = 0
        return
      }
    }
    attempt.value += 1
  } catch {
    failed.value = true
  } finally {
    retrying.value = false
  }
}
</script>

<template>
  <div class="flint-media-preview" :data-media-kind="resolvedKind">
    <div v-if="failed" class="flint-media-preview-error" role="alert">
      <span>{{ t('Could not load media preview.') }}</span>
      <button type="button" class="flint-button flint-button-secondary" :disabled="retrying" @click="retry">
        {{ t('Retry') }}
      </button>
    </div>
    <video v-else-if="resolvedKind === 'video'" :key="effectiveSrc" :src="effectiveSrc" :poster="poster"
           controls playsinline preload="metadata" :aria-label="alt || undefined" @error="failed = true" />
    <audio v-else-if="resolvedKind === 'audio'" :key="effectiveSrc" :src="effectiveSrc"
           controls preload="metadata" :aria-label="alt || undefined" @error="failed = true" />
    <img v-else-if="resolvedKind === 'image'" :key="effectiveSrc" :src="effectiveSrc" :alt="alt"
         loading="lazy" @error="failed = true">
    <iframe v-else-if="resolvedKind === 'pdf'" :key="effectiveSrc" class="flint-media-preview-pdf" :src="effectiveSrc"
            :title="alt || t('PDF preview')" @error="failed = true" />
    <div v-if="openUrl || downloadable" class="flint-media-preview-links">
      <a v-if="openUrl" :href="openUrl" target="_blank" rel="noopener">{{ t('Open file') }}</a>
      <a v-if="downloadable" :href="downloadUrl || activeSrc" download>{{ t('Download') }}</a>
    </div>
  </div>
</template>
