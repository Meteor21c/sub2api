<template>
  <div class="space-y-2.5" data-testid="availability-generated-images">
    <div class="flex flex-wrap items-center justify-between gap-2 text-xs">
      <span class="inline-flex items-center gap-1.5 font-medium text-violet-700 dark:text-violet-300">
        <Icon name="sparkles" size="xs" />
        {{ t('admin.channelTest.generatedImageCount', { count: images.length }) }}
      </span>
      <span v-if="hasPreviewOnly" class="rounded bg-gray-100 px-1.5 py-0.5 text-[11px] text-gray-500 dark:bg-dark-700 dark:text-gray-300">
        {{ t('admin.channelTest.generatedImagePreviewBadge') }}
      </span>
    </div>

    <div
      class="grid gap-3"
      :class="images.length > 1 ? 'grid-cols-1 sm:grid-cols-2' : 'grid-cols-1'"
    >
      <figure
        v-for="(img, idx) in images"
        :key="`${idx}-${img.url.slice(0, 48)}`"
        class="overflow-hidden rounded-xl border border-gray-200 bg-white dark:border-dark-700 dark:bg-dark-900"
      >
        <div
          v-if="!failedIndices.has(idx)"
          class="group relative flex items-center justify-center bg-gray-100/70 p-2 dark:bg-dark-950/60"
        >
          <img
            :src="img.url"
            :alt="t('admin.channelTest.generatedImageAlt', { index: idx + 1 })"
            class="max-h-[22rem] w-full cursor-zoom-in rounded-lg object-contain transition group-hover:opacity-95"
            data-testid="availability-generated-image"
            @click="activeImageIndex = idx"
            @error="markFailed(idx)"
          />
        </div>
        <div
          v-else
          class="flex min-h-32 items-center justify-center px-4 py-6 text-center text-xs text-amber-700 dark:text-amber-300"
        >
          {{ t('admin.channelTest.imageLoadFailed') }}
        </div>
        <figcaption class="flex flex-wrap items-center justify-between gap-2 border-t border-gray-100 px-3 py-2 text-[11px] text-gray-500 dark:border-dark-700 dark:text-gray-400">
          <div class="flex items-center gap-1.5">
            <span class="rounded bg-gray-100 px-1.5 py-0.5 font-mono text-[10px] font-semibold uppercase text-gray-600 dark:bg-dark-800 dark:text-gray-300">
              {{ imageFormatLabel(img) }}
            </span>
            <span v-if="img.preview" class="text-[10px] text-gray-400 dark:text-gray-500">
              {{ t('admin.channelTest.generatedImagePreviewBadge') }}
            </span>
          </div>
          <div class="flex items-center gap-3 font-medium">
            <button
              v-if="!failedIndices.has(idx)"
              type="button"
              class="text-indigo-600 hover:underline dark:text-indigo-300"
              data-testid="availability-generated-image-expand"
              @click="activeImageIndex = idx"
            >
              {{ t('admin.channelTest.expandPreview') }}
            </button>
            <a
              v-if="isDataUrl(img.url)"
              :href="img.url"
              :download="downloadFilename(img, idx)"
              class="text-indigo-600 hover:underline dark:text-indigo-300"
              data-testid="availability-generated-image-download"
            >
              {{ t('admin.channelTest.downloadImage') }}
            </a>
            <a
              v-else
              :href="img.url"
              target="_blank"
              rel="noopener noreferrer"
              class="text-indigo-600 hover:underline dark:text-indigo-300"
              data-testid="availability-generated-image-open"
            >
              {{ t('admin.channelTest.openImage') }}
            </a>
          </div>
        </figcaption>
      </figure>
    </div>

    <BaseDialog
      :show="activeImage != null"
      :title="activeImage ? t('admin.channelTest.generatedImageAlt', { index: (activeImageIndex ?? 0) + 1 }) : ''"
      width="extra-wide"
      @close="activeImageIndex = null"
    >
      <div v-if="activeImage" class="space-y-3">
        <img
          :src="activeImage.url"
          :alt="t('admin.channelTest.generatedImageAlt', { index: (activeImageIndex ?? 0) + 1 })"
          class="max-h-[75vh] w-full rounded-xl bg-gray-100 object-contain dark:bg-dark-950"
        />
        <div class="flex justify-end">
          <a
            v-if="isDataUrl(activeImage.url)"
            :href="activeImage.url"
            :download="downloadFilename(activeImage, activeImageIndex ?? 0)"
            class="btn btn-secondary btn-sm"
          >
            <Icon name="download" size="sm" class="mr-1" />
            {{ t('admin.channelTest.downloadImage') }}
          </a>
          <a
            v-else
            :href="activeImage.url"
            target="_blank"
            rel="noopener noreferrer"
            class="btn btn-secondary btn-sm"
          >
            <Icon name="externalLink" size="sm" class="mr-1" />
            {{ t('admin.channelTest.openImage') }}
          </a>
        </div>
      </div>
    </BaseDialog>
  </div>
</template>

<script setup lang="ts">
import { computed, reactive, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import type { AvailabilityGeneratedImage } from '@/api/admin/availability'
import BaseDialog from '@/components/common/BaseDialog.vue'
import Icon from '@/components/icons/Icon.vue'

const props = defineProps<{
  images: AvailabilityGeneratedImage[]
  turnId?: number | string
}>()

const { t } = useI18n()
const activeImageIndex = ref<number | null>(null)
const failedIndices = reactive(new Set<number>())

const hasPreviewOnly = computed(() => props.images.some(img => img.preview))
const activeImage = computed(() => {
  if (activeImageIndex.value == null) return null
  return props.images[activeImageIndex.value] ?? null
})

watch(() => props.images, () => {
  failedIndices.clear()
  if (activeImageIndex.value != null && !props.images[activeImageIndex.value]) {
    activeImageIndex.value = null
  }
})

function markFailed(idx: number): void {
  failedIndices.add(idx)
  if (activeImageIndex.value === idx) activeImageIndex.value = null
}

function isDataUrl(url: string): boolean {
  return url.startsWith('data:')
}

function imageFormatLabel(img: AvailabilityGeneratedImage): string {
  const mime = (img.mime_type || '').toLowerCase()
  if (mime.includes('png')) return 'PNG'
  if (mime.includes('jpeg') || mime.includes('jpg')) return 'JPEG'
  if (mime.includes('webp')) return 'WEBP'
  if (mime.includes('gif')) return 'GIF'
  const match = /^data:image\/([a-z0-9+.-]+);/i.exec(img.url)
  if (match?.[1]) return match[1].toUpperCase()
  return 'IMAGE'
}

function downloadFilename(img: AvailabilityGeneratedImage, index: number): string {
  const ext = imageFormatLabel(img).toLowerCase().replace('jpeg', 'jpg').replace('image', 'png')
  const suffix = props.turnId != null ? `-${props.turnId}` : ''
  return `availability-image${suffix}-${index + 1}.${ext}`
}
</script>
