<template>
  <article class="card channel-card flex min-w-0 flex-col border-gray-200/80 shadow-sm dark:border-dark-700 dark:bg-dark-800">
    <header class="flex items-start justify-between gap-2">
      <div class="flex min-w-0 items-center gap-2.5">
        <span class="grid h-10 w-10 shrink-0 place-items-center rounded-xl" :class="platformBadgeLightClass(card.platform)">
          <ProviderIcon :provider="card.platform" :size="24" />
        </span>
        <div class="min-w-0">
          <h3 class="break-words text-base font-semibold leading-snug text-gray-900 dark:text-white" :title="card.group_name">
            {{ cardTitle(card.group_name) }}
          </h3>
          <p class="mt-1 flex flex-wrap items-center gap-x-1 text-xs text-gray-500 dark:text-dark-300">
            {{ t('channelMonitorV2.cards.rate') }}
            <span class="font-medium tabular-nums">{{ cardMultiplier(card.rate_multiplier) }}</span>
          </p>
        </div>
      </div>
      <span class="status-pill" :data-state="card.summary.state">
        <span class="state-dot"></span>{{ stateLabel(card.summary.state) }}
      </span>
    </header>

    <dl class="metrics mt-auto grid divide-x divide-gray-200 pb-4 pt-5 tabular-nums dark:divide-dark-600">
      <div>
        <dt>{{ t('channelMonitorV2.cards.availability') }}</dt>
        <dd :class="availabilityColor">{{ summary.availability }}</dd>
      </div>
      <div>
        <dt>{{ t('channelMonitorV2.metrics.ttft') }} <small>P50</small></dt>
        <dd :class="latencyColor">{{ summary.latency }}</dd>
      </div>
      <div>
        <dt>{{ t('channelMonitorV2.metrics.cacheRate') }}</dt>
        <dd :class="{ muted: card.summary.cache_rate == null }">{{ summary.cache }}</dd>
      </div>
    </dl>

    <div class="relative border-t border-gray-100 pt-2.5 dark:border-dark-700">
      <div
        v-if="selected"
        class="pointer-events-none absolute inset-x-0 bottom-full z-10 rounded-xl bg-gray-900 px-3 py-2.5 text-xs text-white shadow-lg dark:bg-dark-950"
        role="tooltip"
      >
        <div class="flex flex-wrap items-center justify-between gap-1 font-medium">
          <span>{{ intervalLabel(selected) }}</span>
          <span class="flex items-center gap-1.5" :data-state="selected.state">
            <span class="state-dot"></span>{{ stateLabel(selected.state) }}
          </span>
        </div>
        <div v-if="selected.point && selected.state !== 'no_eligible_samples'" class="mt-2 grid grid-cols-3 gap-1 text-gray-300">
          <span>{{ t('channelMonitorV2.cards.availability') }}<b>{{ cardPercent(selected.point.availability) }}</b></span>
          <span>{{ t('channelMonitorV2.metrics.ttft') }}<b>{{ cardLatency(selected.point.ttft_p50_ms) }}</b></span>
          <span>{{ t('channelMonitorV2.metrics.cacheRate') }}<b>{{ cardPercent(selected.point.cache_rate) }}</b></span>
        </div>
      </div>
      <div
        v-if="history.length"
        class="timeline flex h-9 items-stretch"
        role="group"
        :aria-label="t('channelMonitorV2.cards.history', { name: card.group_name })"
        @pointerleave="onLeave"
        @keydown.esc="selectedIndex = -1"
      >
        <button
          v-for="(slot, index) in history"
          :key="slot.bucket"
          type="button"
          class="segment"
          :class="{ active: selectedIndex === index }"
          :data-state="slot.state"
          :tabindex="index === focusIndex ? 0 : -1"
          :aria-label="slotLabel(slot)"
          @focus="select(index)"
          @blur="selectedIndex = -1"
          @pointerenter="selectedIndex = index"
          @click="select(index, $event)"
          @keydown.left.prevent="move($event, index - 1)"
          @keydown.right.prevent="move($event, index + 1)"
          @keydown.home.prevent="move($event, 0)"
          @keydown.end.prevent="move($event, history.length - 1)"
        ></button>
      </div>
      <div v-if="history.length" class="axis flex items-center justify-between gap-1 text-[11px] tabular-nums text-gray-500 dark:text-dark-300">
        <span>{{ cardTime(history[0].start, range) }}</span>
        <span class="text-center">{{ card.summary.state === 'empty' ? stateLabel('empty') : t('channelMonitorV2.cards.steps.' + range) }}</span>
        <span>{{ cardTime(history[history.length - 1].end, range) }}</span>
      </div>
      <p v-else class="py-4 text-center text-xs text-gray-500 dark:text-dark-300">{{ t('channelMonitorV2.cards.pending') }}</p>
    </div>
  </article>
</template>

<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import type { CardState, MonitorCard, MonitorRange } from '@/api/channelMonitorV2'
import ProviderIcon from '@/components/user/monitor/ProviderIcon.vue'
import { platformBadgeLightClass } from '@/utils/platformColors'
import {
  cardHistory, cardLatency, cardMultiplier, cardPercent, cardTime, cardTitle, displayMetrics,
  type CardInterval,
} from './monitorCards'

const props = defineProps<{ card: MonitorCard; intervals: CardInterval[]; range: MonitorRange }>()
const { t } = useI18n()
const summary = computed(() => displayMetrics(props.card.summary))
const history = computed(() => cardHistory(props.intervals, props.card))
type Slot = ReturnType<typeof cardHistory>[number]
const selectedIndex = ref(-1)
const focusIndex = ref(0)
const selected = computed(() => history.value[selectedIndex.value])
const stateLabel = (state: CardState) => t('channelMonitorV2.cards.states.' + state)
const availabilityColor = computed(() => {
  const metric = props.card.summary
  if (metric.availability == null) return 'muted'
  if (metric.availability_state === 'critical') return 'bad'
  if (metric.availability_state === 'warning') return 'watch'
  return metric.availability_state === 'healthy' ? 'good' : ''
})
const latencyColor = computed(() => {
  const metric = props.card.summary
  if (metric.ttft_p50_ms == null) return 'muted'
  if (metric.ttft_state === 'critical') return 'bad'
  return metric.ttft_state === 'warning' ? 'watch' : ''
})

function intervalLabel(slot: Slot) {
  const format = props.range === '90m' ? '90m' : undefined
  return cardTime(slot.start, format) + ' – ' + cardTime(slot.end, format)
}
function slotLabel(slot: Slot) {
  const text = [intervalLabel(slot), stateLabel(slot.state)]
  if (slot.point && slot.state !== 'no_eligible_samples') {
    const metrics = displayMetrics(slot.point)
    text.push(t('channelMonitorV2.cards.availability') + ' ' + metrics.availability,
      t('channelMonitorV2.metrics.ttftValue', { value: metrics.latency }),
      t('channelMonitorV2.metrics.cacheRateValue', { value: metrics.cache }))
  }
  return text.join(' · ')
}
function select(index: number, event?: Event) {
  focusIndex.value = index
  selectedIndex.value = index
  // Safari does not focus a tapped button automatically. Focus lets outside
  // taps dismiss the details without registering a global listener per card.
  if (event) (event.currentTarget as HTMLButtonElement).focus({ preventScroll: true })
}
function move(event: KeyboardEvent, index: number) {
  const target = (event.currentTarget as HTMLElement).parentElement?.children[index]
  if (target instanceof HTMLElement) target.focus()
}
function onLeave(event: PointerEvent) {
  if (event.pointerType === 'mouse') selectedIndex.value = -1
}
watch(history, () => {
  selectedIndex.value = -1
  focusIndex.value = Math.max(0, history.value.length - 1)
}, { immediate: true })
</script>

<style scoped>
.channel-card { container-type: inline-size; padding: clamp(1rem, 1.5vw, 1.375rem); padding-bottom: 1rem; }
h3 { overflow-wrap: anywhere; }
.status-pill { @apply inline-flex shrink-0 items-center gap-1.5 rounded-full bg-gray-100 px-2.5 py-1 text-[11px] font-semibold text-gray-600 dark:bg-dark-700 dark:text-dark-200; }
.status-pill[data-state="healthy"] { @apply bg-emerald-50 text-emerald-700 dark:bg-emerald-500/10 dark:text-emerald-300; }
.status-pill[data-state="warning"] { @apply bg-amber-50 text-amber-700 dark:bg-amber-500/10 dark:text-amber-300; }
.status-pill[data-state="critical"] { @apply bg-red-50 text-red-700 dark:bg-red-500/10 dark:text-red-300; }
.state-dot { width: 6px; height: 6px; border-radius: 50%; background: var(--status-color); }
.metrics { grid-template-columns: 1.05fr 1.12fr .92fr; }
.metrics > div + div { padding-left: clamp(.625rem, 5cqw, 1.375rem); }
dt { @apply whitespace-nowrap text-xs text-gray-500 dark:text-dark-300; }
dd { @apply mt-1 font-semibold leading-tight tracking-tight text-gray-900 dark:text-gray-50; font-size: clamp(1.2rem, 7.3cqw, 1.75rem); }
dd.muted { @apply font-medium text-gray-400 dark:text-dark-500; }
dd.good { @apply text-emerald-600 dark:text-emerald-400; }
dd.watch { @apply text-amber-600 dark:text-amber-400; }
dd.bad { @apply text-red-600 dark:text-red-400; }
[role="tooltip"] b { @apply mt-0.5 block font-semibold text-white; }
.segment { @apply flex min-w-0 flex-1 items-center justify-center rounded-md focus-visible:outline focus-visible:outline-2 focus-visible:outline-offset-1 focus-visible:outline-primary-500; touch-action: manipulation; }
.segment::after { content: ''; width: calc(100% - 3px); height: 21px; border-radius: 3px; background: var(--status-color); }
.segment[data-state="empty"]::after { height: 4px; }
.segment[data-state="no_eligible_samples"]::after { height: 7px; }
.segment[data-state="unknown"]::after { height: 10px; }
.segment.active::after { transform: scaleY(1.3); }
.timeline:has(.active) .segment:not(.active)::after { opacity: .6; }
@media (prefers-reduced-motion: no-preference) { .segment::after { transition: opacity .15s, transform .15s; } }
@container (max-width: 290px) {
  .status-pill { @apply gap-1 px-2 text-[10px]; }
  .metrics > div + div { padding-left: .5rem; }
  dt { font-size: 11px; }
  dd { font-size: clamp(1rem, 6.7cqw, 1.2rem); }
  .axis { font-size: 10px; }
}
</style>
