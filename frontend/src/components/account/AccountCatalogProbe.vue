<template>
  <section class="space-y-2 border-t border-gray-200 pt-4 dark:border-dark-600">
    <div class="flex items-center justify-between gap-4">
      <div>
        <span class="input-label mb-0">{{ t(prefix + 'Probe') }}</span>
        <p class="mt-1 text-xs text-gray-500 dark:text-gray-400">
          {{ t(prefix + (automatic ? 'Auto' : 'Observe')) }}
        </p>
      </div>
      <Toggle v-model="enabled" :aria-label="t(prefix + 'Probe')" data-testid="catalog-probe" />
    </div>
    <div v-if="enabled" class="space-y-1 break-words rounded-lg bg-gray-50 p-3 text-xs dark:bg-dark-800">
      <p v-if="!state?.checked_at">{{ t(prefix + 'Waiting') }}</p>
      <template v-else>
        <p :class="state.status === 'ok' ? 'text-green-600 dark:text-green-400' : 'text-amber-600 dark:text-amber-400'">
          {{ new Date(state.checked_at).toLocaleString() }} ·
          {{ state.status === 'ok' ? t(prefix + 'OK', { count: state.count }) : t(prefix + 'Failed') }}
        </p>
        <p v-if="paused.length" class="break-all text-amber-600 dark:text-amber-400">
          {{ t(prefix + 'Paused') }} · {{ paused.join(', ') }}
        </p>
        <details v-for="item in differences" :key="item.title">
          <summary class="cursor-pointer">{{ item.title }} ({{ item.ids.length }})</summary>
          <p class="mt-1 max-h-28 overflow-y-auto break-all">{{ item.ids.join(', ') }}</p>
        </details>
      </template>
    </div>
  </section>
</template>

<script setup lang="ts">
import { computed } from 'vue'
import { useI18n } from 'vue-i18n'
import Toggle from '@/components/common/Toggle.vue'

type Snapshot = {
  checked_at?: string
  count?: number
  status?: string
  until?: string
  paused?: Record<string, boolean>
  pending?: string[]
  missing?: string[]
}

const { t } = useI18n()
const prefix = 'admin.accounts.anthropic.catalog'
const enabled = defineModel<boolean>({ required: true })
const props = defineProps<{ automatic: boolean, snapshot?: unknown }>()
const state = computed(() => props.snapshot as Snapshot | undefined)
const paused = computed(() => props.automatic && Date.parse(state.value?.until || '') > Date.now()
  ? Object.keys(state.value?.paused || {})
  : [])
const differences = computed(() => [
  { title: t(prefix + 'Missing'), ids: state.value?.missing },
  { title: t(prefix + 'Pending'), ids: state.value?.pending }
].filter((row): row is { title: string, ids: string[] } => Array.isArray(row.ids) && row.ids.length > 0))
</script>
