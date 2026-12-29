<template>
  <div data-testid="availability-token-usage" class="space-y-1.5 text-xs text-gray-500 dark:text-gray-400">
    <template v-if="usage">
      <div class="flex flex-wrap items-center gap-x-3 gap-y-1.5 tabular-nums">
        <span class="whitespace-nowrap font-semibold text-gray-900 dark:text-gray-100">{{ count(usage.total_tokens) }} Token</span>
        <span class="whitespace-nowrap">{{ t('admin.channelTest.tokenInput') }} <strong class="font-medium text-gray-800 dark:text-gray-200">{{ count(usage.prompt_tokens) }}</strong></span>
        <span class="whitespace-nowrap">{{ t('admin.channelTest.tokenOutput') }} <strong class="font-medium text-gray-800 dark:text-gray-200">{{ count(usage.completion_tokens) }}</strong></span>
        <span v-if="usage.usage_source === 'upstream'" class="text-[11px]">{{ t('admin.channelTest.tokenReported') }}</span>
        <span v-else-if="usage.usage_source === 'mixed' || usage.usage_source === 'estimated'" class="rounded bg-amber-50 px-1.5 py-0.5 text-[11px] font-medium text-amber-800 dark:bg-amber-400/15 dark:text-amber-200">
          {{ t(usage.usage_source === 'mixed' ? 'admin.channelTest.tokenMixed' : 'admin.channelTest.tokenEstimated') }}
        </span>
      </div>
      <div v-if="account || usage.cached_tokens || usage.cache_creation_tokens || usage.reasoning_tokens" class="flex flex-wrap items-center gap-x-3 gap-y-1 tabular-nums">
        <span v-if="account" class="min-w-0 break-all">{{ t('admin.channelTest.actualAccount') }} {{ account }}</span>
        <span v-if="usage.cached_tokens" class="whitespace-nowrap">{{ t('admin.channelTest.tokenCached') }} {{ count(usage.cached_tokens) }}</span>
        <span v-if="usage.cache_creation_tokens" class="whitespace-nowrap">{{ t('admin.channelTest.tokenCacheWrite') }} {{ count(usage.cache_creation_tokens) }}</span>
        <span v-if="usage.reasoning_tokens" class="whitespace-nowrap">{{ t('admin.channelTest.tokenReasoning') }} {{ count(usage.reasoning_tokens) }}</span>
      </div>
      <div v-if="alert" class="flex flex-wrap gap-x-2 gap-y-1 rounded-lg bg-amber-50 px-2.5 py-1.5 leading-5 text-amber-800 dark:bg-amber-400/15 dark:text-amber-200" data-testid="availability-token-alert">
        <strong>{{ t('modelTests.tokenAlert') }}</strong>
        <span>{{ t('modelTests.tokenAlertDetail', { input: count(usage.prompt_tokens), reference: count(alert.reference), ratio: alert.ratio.toFixed(2) }) }}</span>
      </div>
    </template>
    <span v-else>{{ t('admin.channelTest.tokenMissing') }}</span>
  </div>
</template>

<script setup lang="ts">
import { computed } from 'vue'
import { useI18n } from 'vue-i18n'
import type { AvailabilityTurn } from '@/api/admin/availability'
import { getQuickTestPreset } from '@/utils/availabilityQuickTests'
import { calibratedTokenAlert } from '@/utils/modelTestTokenAlerts'

const props = defineProps<{ turn: AvailabilityTurn; firstTurn: boolean; model: string }>()
const { t } = useI18n()
const usage = computed(() => props.turn.usage)
const count = (value: number) => value.toLocaleString()
const lastAttempt = computed(() => {
  const attempts = props.turn.attempts
  if (!attempts?.length) return
  return attempts.reduce((a, b) => a.index > b.index ? a : b)
})
const account = computed(() => {
  const last = lastAttempt.value
  return last?.account_name || (last?.account_id ? `#${last.account_id}` : '')
})
const alert = computed(() => {
  const { turn, model, firstTurn } = props
  if (!firstTurn || turn.status !== 'succeeded' || ('has_image' in turn && turn.has_image)) return
  if (turn.usage?.usage_source !== 'upstream' || !turn.usage.completion_tokens) return
  const kind = getQuickTestPreset(turn.prompt)
  if (!kind || (lastAttempt.value?.model && lastAttempt.value.model !== model)) return
  return calibratedTokenAlert(kind, model, turn.usage.prompt_tokens)
})
</script>
