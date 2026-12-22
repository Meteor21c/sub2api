<template>
  <div class="channel-status pb-6 text-gray-900 dark:text-white" :aria-busy="loading">
    <header class="flex flex-wrap items-center justify-between gap-4">
      <div class="flex min-w-0 flex-wrap items-center gap-x-3 gap-y-2">
        <p class="flex items-center gap-1.5 text-xs text-gray-500 dark:text-dark-300" role="status">
          <Icon name="clock" size="sm" />
          <span v-if="loading">{{ t('channelMonitorV2.updating') }}</span>
          <span v-else-if="updated">{{ t('channelMonitorV2.cards.updated', { time: updated }) }}</span>
          <span v-else>{{ t('channelMonitorV2.cards.title') }}</span>
        </p>
        <button
          type="button"
          class="btn btn-secondary !h-9 !w-9 !rounded-xl !p-0"
          :disabled="loading" :title="t('common.refresh')" :aria-label="t('common.refresh')"
          @click="refresh"
        >
          <Icon name="refresh" size="sm" :class="{ 'motion-safe:animate-spin': loading }" />
        </button>
        <RouterLink
          v-if="auth.isAdmin"
          :to="{ query: { range, view: 'details' } }"
          class="btn btn-secondary !h-9 !px-3 !text-xs"
        >
          <Icon name="chart" size="sm" />{{ t('channelMonitorV2.cards.details') }}
        </RouterLink>
      </div>
      <div
        class="grid w-full grid-cols-4 gap-0.5 rounded-xl border border-gray-200/80 bg-white p-1 shadow-sm dark:border-dark-700 dark:bg-dark-800 sm:w-auto"
        role="group" :aria-label="t('channelMonitorV2.timeRange')"
      >
        <button
          v-for="period in cardRanges" :key="period" type="button"
          :aria-pressed="period === range"
          class="rounded-lg px-1 py-2 text-[13px] font-medium transition-colors focus-visible:outline-primary-500 sm:px-4"
          :class="period === range
            ? 'bg-primary-50 text-primary-700 dark:bg-primary-500/15 dark:text-primary-300'
            : 'text-gray-500 hover:bg-gray-50 dark:text-dark-300 dark:hover:bg-dark-700'"
          @click="chooseRange(period)"
        >
          {{ t('channelMonitorV2.cards.ranges.' + period) }}
        </button>
      </div>
    </header>

    <div class="mt-4 flex flex-wrap items-center justify-between gap-y-3 text-xs text-gray-500 dark:text-dark-300">
      <ul class="flex w-full flex-wrap items-center justify-between gap-x-2 gap-y-2 text-[11px] sm:w-auto sm:gap-x-5 sm:text-xs">
        <li v-for="state in cardStates" :key="state" class="flex items-center gap-1.5" :data-state="state">
          <span class="swatch"></span>{{ t('channelMonitorV2.cards.states.' + state) }}
        </li>
      </ul>
      <span v-if="data?.items.length && !data.coverage.coverage_complete" class="badge badge-warning">
        {{ t('channelMonitorV2.partialCoverage') }}
      </span>
    </div>

    <div v-if="failed" role="alert" class="card mt-6 flex flex-wrap items-center justify-between gap-3 p-4 text-sm">
      <span>{{ t(data ? 'channelMonitorV2.cards.stale' : 'channelMonitorV2.loadFailed') }}</span>
      <button type="button" class="btn btn-secondary btn-sm" :disabled="loading" @click="refresh">{{ t('channelMonitorV2.cards.retry') }}</button>
    </div>
    <div v-if="loading && !data" class="card-grid mt-7" aria-hidden="true">
      <div v-for="i in 3" :key="i" class="card h-56 p-5 motion-safe:animate-pulse">
        <div class="h-10 w-1/2 rounded-lg bg-gray-100 dark:bg-dark-700"></div>
        <div class="mt-6 h-12 rounded-lg bg-gray-100 dark:bg-dark-700"></div>
        <div class="mt-8 h-5 rounded-lg bg-gray-100 dark:bg-dark-700"></div>
      </div>
    </div>
    <template v-else-if="data">
      <div v-if="!groups.length || !intervals.length" class="card mt-6 py-14 text-center text-sm text-gray-500 dark:text-dark-300">
        {{ t(groups.length ? 'channelMonitorV2.cards.pending' : 'channelMonitorV2.cards.noGroups') }}
      </div>
      <template v-else>
        <section v-for="section in groups" :key="section.platform" class="mt-7">
          <header class="mb-3 flex items-center gap-2.5">
            <h2 class="text-lg font-semibold tracking-tight">{{ platformLabel(section.platform) }}</h2>
            <span class="rounded-full border border-gray-200/80 bg-white px-2 text-xs font-medium leading-5 text-gray-500 dark:border-dark-700 dark:bg-dark-800 dark:text-dark-300">
              {{ section.cards.length }}
            </span>
            <span class="h-px grow bg-gray-200/80 dark:bg-dark-700"></span>
          </header>
          <div class="card-grid">
            <ChannelStatusCard
              v-for="card in section.cards" :key="card.group_id"
              :card="card" :intervals="intervals" :range="range"
            />
          </div>
        </section>
        <details class="mt-6 text-xs leading-6 text-gray-500 dark:text-dark-300">
          <summary class="w-fit cursor-pointer font-medium hover:text-primary-600">{{ t('channelMonitorV2.cards.help') }}</summary>
          <p class="mt-1 max-w-3xl">{{ t('channelMonitorV2.cards.explanation') }}</p>
        </details>
      </template>
    </template>
  </div>
</template>

<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, ref, shallowRef, watch } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import { useI18n } from 'vue-i18n'
import { getCards, type MonitorCardsResponse, type MonitorRange } from '@/api/channelMonitorV2'
import { useAuthStore } from '@/stores/auth'
import Icon from '@/components/icons/Icon.vue'
import ChannelStatusCard from '@/features/channel-monitor-v2/ChannelStatusCard.vue'
import { cardRange, cardRanges, cardStates, cardTime, coveredIntervals, groupCards } from '@/features/channel-monitor-v2/monitorCards'
import { platformLabel } from '@/utils/platformColors'

const auth = useAuthStore()
const route = useRoute()
const router = useRouter()
const { t } = useI18n()
const range = computed(() => cardRange(route.query.range))
const data = shallowRef<MonitorCardsResponse | null>(null)
const loading = ref(false)
const failed = ref(false)
const groups = computed(() => groupCards(data.value?.items ?? []))
const intervals = computed(() => data.value?.items.length ? coveredIntervals(data.value.coverage) : [])
const updated = computed(() => intervals.value.length ? cardTime(intervals.value[intervals.value.length - 1].end) : '')
let request: AbortController | null = null
let timer: number | undefined
let dueAt = 0

function chooseRange(next: MonitorRange) {
  if (range.value !== next) void router.replace({ query: { range: next } })
}

async function refresh() {
  window.clearTimeout(timer)
  request?.abort()
  const active = new AbortController()
  request = active
  loading.value = true
  try {
    const result = await getCards(range.value, auth.isAdmin, active.signal)
    if (active.signal.aborted) return
    data.value = result
    failed.value = false
  } catch {
    if (!active.signal.aborted) failed.value = true
  } finally {
    if (!active.signal.aborted) {
      loading.value = false
      request = null
      const delay = (failed.value || data.value?.refresh_interval_seconds === 60 ? 60 : 300) * 1000
      dueAt = Date.now() + delay
      timer = window.setTimeout(refreshIfVisible, delay)
    }
  }
}
function refreshIfVisible() {
  if (!document.hidden && !request && Date.now() >= dueAt) void refresh()
}
watch([range, () => auth.isAdmin], () => {
  data.value = null
  failed.value = false
  void refresh()
}, { immediate: true })
onMounted(() => document.addEventListener('visibilitychange', refreshIfVisible))
onBeforeUnmount(() => {
  request?.abort()
  window.clearTimeout(timer)
  document.removeEventListener('visibilitychange', refreshIfVisible)
})
</script>

<style scoped>
.channel-status { container-type: inline-size; }
.card-grid { display: grid; gap: 1.125rem; grid-template-columns: minmax(0, 1fr); }
@container (min-width: 650px) { .card-grid { grid-template-columns: repeat(2, minmax(0, 1fr)); } }
@container (min-width: 990px) { .card-grid { grid-template-columns: repeat(3, minmax(0, 1fr)); } }
@container (min-width: 1530px) { .card-grid { grid-template-columns: repeat(4, minmax(0, 1fr)); } }
.channel-status :deep([data-state="healthy"]) { --status-color: #10ad86; }
.channel-status :deep([data-state="warning"]) { --status-color: #e9a22f; }
.channel-status :deep([data-state="critical"]) { --status-color: #ec6b69; }
.channel-status :deep([data-state="unknown"]) { --status-color: #a7b9c9; }
.channel-status :deep([data-state="no_eligible_samples"]) { --status-color: #98a4b6; }
.channel-status :deep([data-state="empty"]) { --status-color: #d0dce5; }
.dark .channel-status :deep([data-state="unknown"]) { --status-color: #73869b; }
.dark .channel-status :deep([data-state="no_eligible_samples"]) { --status-color: #68788d; }
.dark .channel-status :deep([data-state="empty"]) { --status-color: #47586d; }
.swatch { display: block; width: 9px; height: 9px; border-radius: 3px; background: var(--status-color); }
[data-state="unknown"] .swatch { height: 6px; }
[data-state="no_eligible_samples"] .swatch { height: 5px; }
[data-state="empty"] .swatch { height: 3px; }
</style>
