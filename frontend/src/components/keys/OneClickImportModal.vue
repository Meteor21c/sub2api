<template>
  <BaseDialog
    :show="show"
    :title="t('keys.ccsClientSelect.title')"
    width="normal"
    :close-on-click-outside="true"
    @close="emit('close')"
  >
    <div class="space-y-3.5">
      <!-- Default Importer Bar (CC Switch default) -->
      <div
        class="flex items-center justify-between gap-2 rounded-xl border border-gray-200/80 bg-gray-50/80 px-3 py-2 dark:border-dark-700 dark:bg-dark-800/70"
      >
        <div class="flex min-w-0 items-center gap-2">
          <span class="text-xs font-medium text-gray-500 dark:text-dark-400">
            {{ t('keys.ccsClientSelect.importToolLabel') }}
          </span>
          <span
            class="inline-flex items-center gap-1.5 rounded-lg bg-primary-50 px-2 py-0.5 text-xs font-semibold text-primary-700 ring-1 ring-inset ring-primary-500/20 dark:bg-primary-900/30 dark:text-primary-300 dark:ring-primary-400/20"
            data-testid="default-importer-badge"
          >
            <svg class="h-3.5 w-3.5 flex-shrink-0" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2">
              <path stroke-linecap="round" stroke-linejoin="round" d="M7.5 21 3 16.5m0 0L7.5 12M3 16.5h13.5m0-13.5L21 7.5m0 0L16.5 12M21 7.5H7.5" />
            </svg>
            <span>CC Switch</span>
            <span class="rounded bg-primary-600/15 px-1 py-px text-[10px] font-medium dark:bg-primary-400/20">
              {{ t('keys.ccsClientSelect.defaultTag') }}
            </span>
          </span>
        </div>
        <a
          href="https://ccswitch.io"
          target="_blank"
          rel="noopener noreferrer"
          class="inline-flex flex-shrink-0 items-center gap-1 text-xs font-medium text-primary-600 hover:text-primary-700 dark:text-primary-400 dark:hover:text-primary-300"
        >
          <span>{{ t('keys.ccsClientSelect.downloadCcSwitch') }}</span>
          <Icon name="externalLink" size="xs" />
        </a>
      </div>

      <!-- Provider Name & Model Inputs -->
      <div class="grid grid-cols-1 gap-2.5 sm:grid-cols-2">
        <div>
          <label
            for="one-click-provider-name"
            class="mb-1 block text-xs font-medium text-gray-700 dark:text-gray-300"
          >
            {{ t('keys.ccsClientSelect.providerNameLabel') }}
          </label>
          <div class="relative flex items-center">
            <img
              v-if="validSiteLogo"
              :src="validSiteLogo"
              alt=""
              class="pointer-events-none absolute left-2.5 h-4 w-4 rounded object-contain"
            />
            <input
              id="one-click-provider-name"
              v-model="providerName"
              type="text"
              data-testid="ccs-provider-name-input"
              :placeholder="defaultProviderName"
              :class="[
                'w-full rounded-lg border border-gray-200 bg-white py-1.5 pr-3 text-sm text-gray-900 placeholder-gray-400 outline-none transition-colors focus:border-primary-500 focus:ring-1 focus:ring-primary-500 dark:border-dark-600 dark:bg-dark-800 dark:text-white dark:placeholder-dark-400',
                validSiteLogo ? 'pl-8' : 'pl-3'
              ]"
            />
          </div>
        </div>

        <div>
          <label
            for="one-click-model-name"
            class="mb-1 block text-xs font-medium text-gray-700 dark:text-gray-300"
          >
            {{ t('keys.ccsClientSelect.modelNameLabel') }}
          </label>
          <input
            id="one-click-model-name"
            v-model="modelName"
            type="text"
            data-testid="ccs-model-name-input"
            :placeholder="defaultModelPlaceholder"
            class="w-full rounded-lg border border-gray-200 bg-white px-3 py-1.5 text-sm text-gray-900 placeholder-gray-400 outline-none transition-colors focus:border-primary-500 focus:ring-1 focus:ring-primary-500 dark:border-dark-600 dark:bg-dark-800 dark:text-white dark:placeholder-dark-400"
          />
        </div>
      </div>

      <p class="text-xs leading-relaxed text-gray-500 dark:text-dark-400">
        {{ t('keys.ccsClientSelect.modelHint') }}
      </p>

      <!-- Compact Scrollable Client List -->
      <div
        class="max-h-[380px] overflow-y-auto rounded-xl border border-gray-200 bg-white divide-y divide-gray-100 dark:border-dark-700 dark:bg-dark-900/40 dark:divide-dark-700/80"
        data-testid="ccs-client-list"
      >
        <button
          v-for="option in clientOptions"
          :key="option.clientType"
          type="button"
          :disabled="option.disabled"
          :data-testid="`ccs-client-option-${option.clientType}`"
          :class="[
            'group flex w-full items-center gap-3 px-3.5 py-2.5 text-left transition-colors',
            option.disabled
              ? 'cursor-not-allowed bg-gray-50/70 opacity-55 dark:bg-dark-800/40'
              : 'hover:bg-primary-50/60 focus-visible:bg-primary-50/60 focus-visible:outline-none dark:hover:bg-primary-900/20 dark:focus-visible:bg-primary-900/20'
          ]"
          @click="handleSelect(option)"
        >
          <!-- Client Logo Badge -->
          <div
            :class="[
              'flex h-8 w-8 flex-shrink-0 items-center justify-center rounded-lg ring-1 ring-inset',
              clientLogoStyle(option.clientType)
            ]"
          >
            <!-- OpenAI / Codex CLI -->
            <PlatformIcon
              v-if="option.clientType === 'codex-http' || option.clientType === 'codex-websocket'"
              platform="openai"
              size="md"
            />
            <!-- Anthropic / Claude Code & Claude Desktop -->
            <PlatformIcon
              v-else-if="option.clientType === 'claude' || option.clientType === 'claude-desktop'"
              platform="anthropic"
              size="md"
            />
            <!-- Gemini CLI -->
            <PlatformIcon
              v-else-if="option.clientType === 'gemini'"
              platform="gemini"
              size="md"
            />
            <!-- DeepSeek Harness -->
            <PlatformIcon
              v-else-if="option.clientType === 'dsh'"
              platform="deepseek"
              size="md"
            />
            <!-- Antigravity -->
            <PlatformIcon
              v-else-if="option.clientType === 'agy'"
              platform="antigravity"
              size="md"
            />
            <!-- OpenCode -->
            <PlatformIcon
              v-else-if="option.clientType === 'opencode'"
              platform="opencode_go"
              size="md"
            />
            <!-- Grok Build -->
            <PlatformIcon
              v-else-if="option.clientType === 'grokbuild'"
              platform="grok"
              size="md"
            />
            <!-- Hermes (winged H emblem) -->
            <svg
              v-else-if="option.clientType === 'hermes'"
              class="h-4 w-4"
              viewBox="0 0 24 24"
              fill="none"
              stroke="currentColor"
              stroke-width="2"
              stroke-linecap="round"
              stroke-linejoin="round"
            >
              <path d="M4 7c3 0 5-2 8-2s5 2 8 2" />
              <path d="M7 7v12M17 7v12M7 13h10" />
            </svg>
            <!-- WorkBuddy (briefcase spark) -->
            <svg
              v-else-if="option.clientType === 'workbuddy'"
              class="h-4 w-4"
              viewBox="0 0 24 24"
              fill="none"
              stroke="currentColor"
              stroke-width="2"
              stroke-linecap="round"
              stroke-linejoin="round"
            >
              <rect x="3" y="7" width="18" height="13" rx="2" />
              <path d="M8 7V5a2 2 0 0 1 2-2h4a2 2 0 0 1 2 2v2" />
              <path d="M12 11v5M9.5 13.5h5" />
            </svg>
            <!-- ZCode (stylized Z code mark) -->
            <svg
              v-else-if="option.clientType === 'zcode'"
              class="h-4 w-4"
              viewBox="0 0 24 24"
              fill="none"
              stroke="currentColor"
              stroke-width="2.2"
              stroke-linecap="round"
              stroke-linejoin="round"
            >
              <path d="M6 6h12L6 18h12" />
            </svg>
            <!-- OpenClaw (triple claw mark) -->
            <svg
              v-else
              class="h-4 w-4"
              viewBox="0 0 24 24"
              fill="none"
              stroke="currentColor"
              stroke-width="2.1"
              stroke-linecap="round"
              stroke-linejoin="round"
            >
              <path d="M7 4c-1.5 5-1.5 11 0 16M12 3c-1 6-1 12 0 18M17 4c-1.5 5-1.5 11 0 16" />
            </svg>
          </div>

          <!-- Client Name, Badges & Description -->
          <div class="min-w-0 flex-1">
            <div class="flex flex-wrap items-center gap-1.5">
              <span class="truncate text-sm font-medium text-gray-900 dark:text-white">
                {{ t(`keys.ccsClientSelect.${option.labelKey}`) }}
              </span>
              <span
                v-if="option.recommended && !option.disabled"
                class="rounded bg-primary-100 px-1.5 py-0.5 text-[10px] font-semibold text-primary-700 dark:bg-primary-900/40 dark:text-primary-300"
              >
                {{ t('keys.ccsClientSelect.recommendedTag') }}
              </span>
              <span
                v-if="!option.disabled"
                class="rounded bg-gray-100 px-1.5 py-0.5 text-[10px] font-medium text-gray-600 dark:bg-dark-700 dark:text-dark-300"
              >
                {{ option.apiFormatBadge }}
              </span>
            </div>
            <p class="mt-0.5 truncate text-xs text-gray-500 dark:text-dark-400">
              {{
                option.disabled && option.disabledReasonKey
                  ? t(`keys.ccsClientSelect.${option.disabledReasonKey}`)
                  : t(`keys.ccsClientSelect.${option.descKey}`)
              }}
            </p>
          </div>

          <!-- Right Action Indicator -->
          <div class="flex flex-shrink-0 items-center">
            <span
              v-if="option.disabled"
              class="text-xs text-gray-400 dark:text-dark-500"
            >
              {{ t('keys.ccsClientSelect.unavailableTag') }}
            </span>
            <span
              v-else
              class="inline-flex items-center gap-1 rounded-md px-2 py-1 text-xs font-medium text-gray-500 transition-colors group-hover:bg-primary-600 group-hover:text-white dark:text-dark-300 dark:group-hover:bg-primary-500 dark:group-hover:text-white"
            >
              <span>{{ t('keys.ccsClientSelect.importAction') }}</span>
              <Icon name="chevronRight" size="xs" />
            </span>
          </div>
        </button>
      </div>
    </div>

    <template #footer>
      <div class="flex justify-end">
        <button type="button" class="btn btn-secondary" @click="emit('close')">
          {{ t('common.cancel') }}
        </button>
      </div>
    </template>
  </BaseDialog>
</template>

<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import BaseDialog from '@/components/common/BaseDialog.vue'
import PlatformIcon from '@/components/common/PlatformIcon.vue'
import Icon from '@/components/icons/Icon.vue'
import type { ApiKey } from '@/types'
import {
  formatCcSwitchProviderName,
  getDefaultCcSwitchModel,
  normalizeCcSwitchIconUrl,
  resolveCcSwitchClientOptions,
  type CcSwitchClientOption,
  type CcSwitchClientType
} from '@/utils/ccswitchImport'

const props = defineProps<{
  show: boolean
  apiKeyRow: ApiKey | null
  siteName?: string | null
  siteLogo?: string | null
}>()

const emit = defineEmits<{
  (e: 'close'): void
  (
    e: 'select',
    payload: {
      clientType: CcSwitchClientType
      providerName: string
      model: string
    }
  ): void
}>()

const { t } = useI18n()

const providerName = ref('')
const modelName = ref('')

const platform = computed(() => props.apiKeyRow?.group?.platform || 'anthropic')

const defaultProviderName = computed(() =>
  formatCcSwitchProviderName(props.siteName, props.apiKeyRow?.name)
)

const defaultModelPlaceholder = computed(() => getDefaultCcSwitchModel(platform.value))

const validSiteLogo = computed(() => normalizeCcSwitchIconUrl(props.siteLogo))

const clientOptions = computed(() => resolveCcSwitchClientOptions(platform.value))

watch(
  () => [props.show, props.apiKeyRow?.id, props.apiKeyRow?.name, props.siteName] as const,
  ([isOpen]) => {
    if (isOpen) {
      providerName.value = defaultProviderName.value
      modelName.value = ''
    }
  },
  { immediate: true }
)

const clientLogoStyle = (clientType: CcSwitchClientType): string => {
  switch (clientType) {
    case 'codex-http':
      return 'bg-emerald-50 text-emerald-700 ring-emerald-500/20 dark:bg-emerald-900/30 dark:text-emerald-300'
    case 'codex-websocket':
      return 'bg-teal-50 text-teal-700 ring-teal-500/20 dark:bg-teal-900/30 dark:text-teal-300'
    case 'claude':
      return 'bg-amber-50 text-amber-700 ring-amber-500/20 dark:bg-amber-900/30 dark:text-amber-300'
    case 'claude-desktop':
      return 'bg-orange-50 text-orange-700 ring-orange-500/20 dark:bg-orange-900/30 dark:text-orange-300'
    case 'gemini':
      return 'bg-blue-50 text-blue-700 ring-blue-500/20 dark:bg-blue-900/30 dark:text-blue-300'
    case 'hermes':
      return 'bg-violet-50 text-violet-700 ring-violet-500/20 dark:bg-violet-900/30 dark:text-violet-300'
    case 'dsh':
      return 'bg-sky-50 text-sky-700 ring-sky-500/20 dark:bg-sky-900/30 dark:text-sky-300'
    case 'agy':
      return 'bg-rose-50 text-rose-700 ring-rose-500/20 dark:bg-rose-900/30 dark:text-rose-300'
    case 'workbuddy':
      return 'bg-cyan-50 text-cyan-700 ring-cyan-500/20 dark:bg-cyan-900/30 dark:text-cyan-300'
    case 'zcode':
      return 'bg-indigo-50 text-indigo-700 ring-indigo-500/20 dark:bg-indigo-900/30 dark:text-indigo-300'
    case 'opencode':
      return 'bg-slate-100 text-slate-700 ring-slate-500/20 dark:bg-dark-700 dark:text-slate-200'
    case 'openclaw':
      return 'bg-red-50 text-red-700 ring-red-500/20 dark:bg-red-900/30 dark:text-red-300'
    case 'grokbuild':
      return 'bg-zinc-100 text-zinc-800 ring-zinc-500/20 dark:bg-dark-700 dark:text-zinc-200'
  }
}

const handleSelect = (option: CcSwitchClientOption) => {
  if (option.disabled) return
  emit('select', {
    clientType: option.clientType,
    providerName: providerName.value.trim() || defaultProviderName.value,
    model: modelName.value.trim()
  })
}
</script>
