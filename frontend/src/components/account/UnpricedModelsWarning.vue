<template>
  <div
    v-if="unpricedEntries.length > 0"
    data-testid="unpriced-models-warning"
    role="alert"
    class="rounded-lg border border-amber-300 bg-amber-50 p-3 text-xs text-amber-900 dark:border-amber-700/80 dark:bg-amber-950/40 dark:text-amber-200"
  >
    <div class="flex items-start gap-2">
      <svg
        class="mt-0.5 h-4 w-4 shrink-0 text-amber-600 dark:text-amber-400"
        fill="none"
        viewBox="0 0 24 24"
        stroke="currentColor"
      >
        <path
          stroke-linecap="round"
          stroke-linejoin="round"
          stroke-width="2"
          d="M12 9v2m0 4h.01M10.29 3.86l-7.5 13A1 1 0 003.65 18.5h16.7a1 1 0 00.86-1.5l-7.5-13a1 1 0 00-1.72 0z"
        />
      </svg>
      <div class="min-w-0 flex-1">
        <div class="font-semibold text-amber-900 dark:text-amber-100">
          {{ t('admin.accounts.unpricedModelsTitle', { count: unpricedEntries.length }) }}
        </div>
        <p class="mt-0.5 leading-relaxed text-amber-800 dark:text-amber-200/90">
          {{ t('admin.accounts.unpricedModelsHint') }}
        </p>
        <div class="mt-2 flex flex-wrap gap-1.5">
          <span
            v-for="item in unpricedEntries"
            :key="item.label"
            data-testid="unpriced-model-tag"
            class="inline-flex items-center gap-1 rounded border border-amber-400/70 bg-amber-100 px-1.5 py-0.5 font-mono text-[11px] font-medium text-amber-950 dark:border-amber-600/70 dark:bg-amber-900/60 dark:text-amber-100"
          >
            <span>{{ item.label }}</span>
            <span
              v-if="item.missingGroups.length > 0"
              class="font-sans text-[10px] font-normal text-amber-700 dark:text-amber-300"
            >
              ({{ item.missingGroups.join(', ') }})
            </span>
          </span>
        </div>
      </div>
    </div>
  </div>
</template>

<script setup lang="ts">
import { computed, onUnmounted, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import channelsAPI, { type ModelPricingCheckItem } from '@/api/admin/channels'

interface UnpricedEntry {
  model: string
  label: string
  missingGroups: string[]
}

const { t } = useI18n()

const props = withDefaults(defineProps<{
  models?: string[]
  modelMappings?: { from: string; to: string }[]
  groupIds?: number[]
  platform?: string
  locallyPricedModels?: string[]
}>(), {
  models: () => [],
  modelMappings: () => [],
  groupIds: () => [],
  platform: '',
  locallyPricedModels: () => []
})

const emit = defineEmits<{
  'update:unpricedModels': [models: string[]]
}>()

const checkResults = ref<Map<string, ModelPricingCheckItem>>(new Map())
let debounceTimer: ReturnType<typeof setTimeout> | null = null
let requestSeq = 0

function matchesLocallyPriced(model: string, patterns: string[]): boolean {
  const lower = model.trim().toLowerCase()
  if (!lower) return false
  for (const raw of patterns) {
    const p = raw.trim().toLowerCase()
    if (!p) continue
    if (p === lower) return true
    if (p.endsWith('*') && lower.startsWith(p.slice(0, -1))) return true
  }
  return false
}

const normalizedModelsToQuery = computed(() => {
  const set = new Map<string, string>()
  const add = (raw?: string) => {
    const trimmed = (raw || '').trim()
    if (!trimmed || trimmed.includes('*')) return
    if (matchesLocallyPriced(trimmed, props.locallyPricedModels)) return
    const key = trimmed.toLowerCase()
    if (!set.has(key)) set.set(key, trimmed)
  }
  for (const m of props.models) add(m)
  for (const mapping of props.modelMappings) {
    add(mapping.from)
    add(mapping.to)
  }
  return Array.from(set.values()).slice(0, 200)
})

const normalizedGroupIds = computed(() =>
  Array.from(new Set((props.groupIds || []).filter((id) => typeof id === 'number' && id > 0))).sort((a, b) => a - b)
)

const normalizedPlatform = computed(() => (props.platform || '').trim().toLowerCase())

const unpricedEntries = computed<UnpricedEntry[]>(() => {
  const map = checkResults.value
  const entries: UnpricedEntry[] = []
  const seen = new Set<string>()
  const isLocallyCovered = (m: string) => matchesLocallyPriced(m, props.locallyPricedModels)
  const isPriced = (m: string) => {
    const trimmed = m.trim()
    if (!trimmed || trimmed.includes('*') || isLocallyCovered(trimmed)) return true
    const item = map.get(trimmed.toLowerCase())
    // While in-flight or unknown, default to priced to avoid flicker.
    return item ? item.priced : true
  }
  const missingGroupsFor = (m: string) => map.get(m.trim().toLowerCase())?.missing_groups || []

  for (const raw of props.models) {
    const m = raw.trim()
    if (!m || isPriced(m)) continue
    const key = m.toLowerCase()
    if (seen.has(key)) continue
    seen.add(key)
    entries.push({ model: m, label: m, missingGroups: missingGroupsFor(m) })
  }

  for (const mapping of props.modelMappings) {
    const from = (mapping.from || '').trim()
    const to = (mapping.to || '').trim()
    if (!from && !to) continue
    if (normalizedPlatform.value === 'ollama_cloud') {
      if (to && !isPriced(to)) {
        const key = to.toLowerCase()
        if (!seen.has(key)) {
          seen.add(key)
          entries.push({ model: to, label: from && from !== to ? `${from} → ${to}` : to, missingGroups: missingGroupsFor(to) })
        }
      }
      continue
    }
    const candidates = [to, from].filter((m) => Boolean(m && !m.includes('*')))
    if (candidates.length === 0) continue
    if (candidates.some((m) => isPriced(m))) continue
    const primary = to || from
    const key = primary.toLowerCase()
    if (seen.has(key)) continue
    seen.add(key)
    entries.push({
      model: primary,
      label: from && to && from !== to ? `${from} → ${to}` : primary,
      missingGroups: missingGroupsFor(primary)
    })
  }

  return entries
})

watch(
  unpricedEntries,
  (list) => {
    emit('update:unpricedModels', list.map((item) => item.model))
  },
  { immediate: true }
)

async function runCheck() {
  const models = normalizedModelsToQuery.value
  if (models.length === 0) {
    checkResults.value = new Map()
    return
  }
  if (typeof channelsAPI?.checkModelsPricing !== 'function') {
    return
  }
  const seq = ++requestSeq
  try {
    const res = await channelsAPI.checkModelsPricing({
      models,
      group_ids: normalizedGroupIds.value,
      platform: normalizedPlatform.value || undefined
    })
    if (seq !== requestSeq) return
    const next = new Map<string, ModelPricingCheckItem>()
    for (const item of res?.results || []) {
      if (item?.model) {
        next.set(item.model.trim().toLowerCase(), item)
      }
    }
    checkResults.value = next
  } catch {
    // Advisory check: ignore transient network errors without blocking form editing.
  }
}

watch(
  [normalizedModelsToQuery, normalizedGroupIds, normalizedPlatform],
  () => {
    if (debounceTimer) clearTimeout(debounceTimer)
    if (normalizedModelsToQuery.value.length === 0) {
      requestSeq += 1
      checkResults.value = new Map()
      return
    }
    debounceTimer = setTimeout(() => {
      void runCheck()
    }, 250)
  },
  { immediate: true }
)

onUnmounted(() => {
  requestSeq += 1
  if (debounceTimer) clearTimeout(debounceTimer)
})
</script>
