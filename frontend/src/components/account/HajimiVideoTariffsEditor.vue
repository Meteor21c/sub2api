<template>
  <fieldset class="space-y-3 rounded-lg border border-gray-200 p-3 dark:border-dark-600">
    <legend class="input-label mb-0 px-1">{{ t(`${label}.title`) }}</legend>
    <p class="text-xs text-gray-500 dark:text-gray-400">{{ t(`${label}.hint`) }}</p>
    <div
      v-for="model in hajimiVideoModels"
      :key="model"
      class="grid grid-cols-3 items-center gap-2 border-b border-gray-100 pb-2 last:border-0 dark:border-dark-700 sm:grid-cols-[minmax(0,1.25fr)_repeat(3,minmax(0,1fr))]"
    >
      <span class="col-span-3 break-words text-xs font-medium text-gray-700 dark:text-gray-200 sm:col-span-1">
        {{ model }}
      </span>
      <label v-for="field in hajimiPriceFields" :key="field" class="min-w-0">
        <span class="block text-xs text-gray-600 dark:text-gray-400">{{ t(`${label}.${field}`) }}</span>
        <input
          type="number"
          min="0"
          step="any"
          class="input mt-1"
          :aria-label="`${model} ${t(`${label}.${field}`)}`"
          :value="modelValue[model]?.[field] ?? ''"
          @input="setValue(model, field, $event)"
        />
      </label>
    </div>
  </fieldset>
</template>

<script setup lang="ts">
import { useI18n } from 'vue-i18n'
import { hajimiPriceFields, hajimiVideoModels, type HajimiPriceDraft, type HajimiPriceField, type HajimiVideoModel } from './hajimiVideoTariffs'

const modelValue = defineModel<HajimiPriceDraft>({ required: true })
const { t } = useI18n()
const label = 'admin.accounts.hajimiVideoTariffs'

function setValue(model: HajimiVideoModel, field: HajimiPriceField, event: Event) {
  const value = (event.target as HTMLInputElement).value
  modelValue.value = {
    ...modelValue.value,
    [model]: { ...modelValue.value[model], [field]: value }
  }
}
</script>
