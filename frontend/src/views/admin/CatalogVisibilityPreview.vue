<template>
  <section v-if="models.length" class="rounded-xl border border-gray-200 p-3.5 dark:border-dark-600" aria-label="客户侧模型列表预览">
    <h4 class="text-sm font-semibold">客户侧模型列表预览</h4>
    <p class="mt-1 text-xs text-gray-500 dark:text-gray-400">按绑定分组的当前配置预览 /v1/models。客户仍需有分组权限。</p>
    <p v-if="loading" class="mt-3 text-sm text-gray-500 dark:text-gray-400" role="status">正在核对分组规则…</p>
    <div v-else-if="error" class="mt-3 flex flex-wrap items-center gap-2 text-sm text-amber-700 dark:text-amber-400" role="status">
      <span>{{ error }}</span>
      <button type="button" class="font-medium text-primary-600 hover:underline dark:text-primary-400" @click="retry++">重试预览</button>
    </div>
    <ul v-else class="mt-2 divide-y divide-gray-100 dark:divide-dark-700">
      <li v-for="item in preview" :key="item.model" class="py-2 last:pb-0">
        <code class="break-all text-xs font-medium">{{ item.model }}</code>
        <p v-if="!item.groups?.length" class="mt-1 text-xs text-gray-500 dark:text-gray-400">此账号未绑定分组</p>
        <ul v-else class="mt-1.5 flex flex-wrap gap-1.5">
          <li v-for="group in item.groups" :key="group.group_id" class="max-w-full break-words rounded-md px-2 py-1 text-xs"
            :class="group.status === 'visible' || group.status === 'already_visible'
              ? 'bg-emerald-50 text-emerald-800 dark:bg-emerald-950/40 dark:text-emerald-300'
              : 'bg-gray-100 text-gray-700 dark:bg-dark-700 dark:text-gray-200'">
            <span class="font-medium">{{ group.name }}</span> · {{ statusLabels[group.status] ?? '待核对' }}
          </li>
        </ul>
      </li>
    </ul>
  </section>
</template>

<script setup lang="ts">
import { ref, watch } from 'vue'
import { businessMonitorAPI, type CatalogModelVisibility } from '@/api/admin/businessMonitor'

const props = defineProps<{ accountId: number; checkedAt: string; models: string[] }>()
const preview = ref<CatalogModelVisibility[]>([])
const loading = ref(false)
const error = ref('')
const retry = ref(0)
const statusLabels: Record<CatalogModelVisibility['groups'][number]['status'], string> = {
  visible: '同步后可见',
  already_visible: '已可见',
  allowlist: '白名单未放行',
  channel_pricing: '渠道定价未覆盖',
  platform: '平台范围未放行',
  disabled: '分组已停用',
  dynamic: '需按客户 Key 确认',
  not_listed: '同步后仍未列出'
}

watch([() => props.accountId, () => props.checkedAt, () => [...props.models], retry], async (
  [accountId, checkedAt, models], _previous, onCleanup
) => {
  preview.value = []
  error.value = ''
  loading.value = models.length > 0
  if (!models.length) return
  const request = new AbortController()
  onCleanup(() => request.abort())
  try {
    const rows = await businessMonitorAPI.previewCatalogVisibility(accountId, checkedAt, models, request.signal)
    if (!request.signal.aborted) preview.value = rows
  } catch (err) {
    if (!request.signal.aborted) {
      error.value = err && typeof err === 'object' && 'message' in err
        ? String(err.message)
        : '暂时无法预览，请重试。'
    }
  } finally {
    if (!request.signal.aborted) loading.value = false
  }
}, { immediate: true })
</script>
