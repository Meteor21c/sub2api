<template>
  <section class="card min-w-0 overflow-hidden" aria-label="文本模型变动">
    <div class="space-y-4 border-b border-gray-100 p-4 dark:border-dark-700 sm:p-5">
      <div class="flex flex-wrap items-center justify-between gap-3">
        <div>
          <h2 class="text-lg font-semibold">文本模型变动</h2>
          <p class="mt-1 text-sm text-gray-500 dark:text-gray-400">
            {{ rows.length }} 个账号 · 每小时探测 · 北京时间
          </p>
        </div>
        <div class="flex w-full flex-wrap items-center gap-2 sm:w-auto">
          <input v-model.trim="search" class="input min-w-0 flex-1 sm:w-56" type="search" aria-label="搜索账号或模型" placeholder="搜索账号或模型" />
          <button class="btn btn-secondary gap-1.5" :disabled="busy" @click="load()">
            <Icon name="refresh" size="sm" :class="{ 'animate-spin': loading }" />刷新列表
          </button>
        </div>
      </div>
      <div class="flex flex-wrap gap-2">
        <button v-for="filter in filters" :key="filter.id" class="rounded-lg px-3 py-2 text-sm font-medium"
          :class="view === filter.id ? 'bg-primary-600 text-white' : 'bg-gray-100 text-gray-600 hover:bg-gray-200 dark:bg-dark-700 dark:text-gray-300'"
          :aria-pressed="view === filter.id" @click="view = filter.id">
          {{ filter.label }} <span class="ml-1 tabular-nums opacity-80">{{ filter.count }}</span>
        </button>
      </div>
    </div>
    <div v-if="error" class="bg-red-50 px-5 py-3 text-sm text-red-700 dark:bg-red-950/30 dark:text-red-300" role="alert">{{ error }}</div>
    <div v-else-if="notice" class="bg-emerald-50 px-5 py-3 text-sm text-emerald-700 dark:bg-emerald-950/30 dark:text-emerald-300" role="status">{{ notice }}</div>
    <p v-if="loading && !rows.length" class="p-10 text-center text-gray-500">正在读取模型变动…</p>
    <p v-else-if="!visible.length && !error" class="p-10 text-center text-gray-500">
      {{ search ? '未找到匹配的账号或模型' : view === 'history' ? '近 7 天暂无上游变动记录' : view === 'pending' ? '暂无待同步的模型' : view === 'error' ? '暂无探测异常' : '暂无已开启探测的文本账号' }}
    </p>
    <div v-else class="divide-y divide-gray-100 dark:divide-dark-700">
      <article v-for="row in visible" :key="row.id" class="grid min-w-0 items-start gap-4 p-4 sm:p-5 lg:grid-cols-[minmax(12rem,1fr)_minmax(0,2.4fr)_auto]" :data-account="row.id">
        <div class="min-w-0">
          <h3 class="break-all font-semibold">{{ row.name }}</h3>
          <div class="mt-1.5 flex flex-wrap items-center gap-2 text-xs text-gray-500 dark:text-gray-400">
            <span class="rounded bg-gray-100 px-1.5 py-0.5 font-medium dark:bg-dark-700">{{ row.platform }}</span>
            <span>#{{ row.id }}</span>
            <span v-if="row.status === 'ok'">{{ row.count }} 个文本模型</span>
          </div>
          <p class="mt-2 text-xs text-gray-500 dark:text-gray-400">
            {{ row.checked_at ? '探测于 ' + businessTime(row.checked_at) : '等待首次探测' }}
          </p>
          <p v-if="row.synced_at" class="mt-1 text-xs text-gray-500">上次同步 {{ businessTime(row.synced_at) }}</p>
        </div>
        <div class="min-w-0 space-y-2 text-sm">
          <template v-if="view === 'history'">
            <div v-for="(event, i) in row.changes" :key="event.at + i" class="space-y-1.5">
              <time class="text-xs text-gray-500">{{ businessTime(event.at) }} · {{ event.synced ? '本站已同步' : '上游变动' }}</time>
              <CatalogDelta :added="event.added" :removed="event.removed" :historical="!event.synced" />
            </div>
          </template>
          <template v-else>
            <p v-if="abnormal(row)" class="font-medium text-amber-700 dark:text-amber-300">
              {{ row.status === 'incomplete' ? '列表不完整' : '探测失败' }} · 已保留原配置
            </p>
            <p v-else-if="row.status === 'waiting'" class="text-gray-500">预计 {{ businessTime(row.next_at) }} 探测</p>
            <p v-else-if="!pending(row) && !row.protected?.length" class="text-gray-500">与上游一致</p>
            <CatalogDelta :added="row.added" :removed="row.removed" />
            <p v-if="row.paused?.length" class="break-all text-amber-700 dark:text-amber-300">暂时跳过 · {{ row.paused.join('、') }}</p>
            <p v-if="row.protected?.length" class="break-all text-gray-500">需手动核对 · {{ row.protected.join('、') }}</p>
          </template>
        </div>
        <div class="flex flex-wrap items-center gap-2 lg:justify-end">
          <button v-if="view !== 'history' && pending(row)" class="btn btn-primary btn-sm" :disabled="busy" @click="openSelection(row)">
            {{ working === row.id && syncing ? '同步中…' : '选择同步' }}
          </button>
          <button class="btn btn-secondary btn-sm" :disabled="busy" @click="act(row, false)">
            {{ working === row.id && !syncing ? '探测中…' : '重新探测' }}
          </button>
        </div>
      </article>
    </div>
    <BaseDialog v-if="selected" :show="true" title="选择要同步的模型" width="normal" @close="selected = null">
      <div class="space-y-5">
        <div>
          <p class="break-all font-medium">{{ selected.name }} · #{{ selected.id }}</p>
          <p class="mt-1 text-sm text-gray-500 dark:text-gray-400">只同步勾选的模型，未选项保留在待同步列表。</p>
        </div>
        <section v-for="group in selectionGroups" :key="group.key" :aria-label="group.label">
          <div class="mb-2 flex items-center justify-between gap-2 text-sm">
            <h4 class="font-semibold" :class="group.key === 'added' ? 'text-emerald-700 dark:text-emerald-400' : 'text-rose-700 dark:text-rose-400'">
              {{ group.label }} <span class="ml-1 tabular-nums">{{ chosen[group.key].length }} / {{ group.ids.length }}</span>
            </h4>
            <button type="button" class="rounded px-2 py-1 font-medium text-primary-600 hover:bg-primary-50 dark:text-primary-400 dark:hover:bg-dark-700"
              @click="chosen[group.key] = group.all ? [] : [...group.ids]">
              {{ group.all ? '取消全选' : '全选' }}{{ group.label }}
            </button>
          </div>
          <div class="divide-y divide-gray-100 overflow-hidden rounded-xl border border-gray-200 dark:divide-dark-700 dark:border-dark-600">
            <label v-for="id in group.ids" :key="id" class="flex cursor-pointer items-center gap-3 px-3 py-2.5 hover:bg-gray-50 dark:hover:bg-dark-700"
              :class="chosen[group.key].includes(id) ? (group.key === 'added' ? 'bg-emerald-50 dark:bg-emerald-950/40' : 'bg-rose-50 dark:bg-rose-950/40') : ''">
              <input v-model="chosen[group.key]" type="checkbox" :value="id" :aria-label="group.label + ' ' + id"
                class="h-4 w-4 shrink-0 rounded" :class="group.key === 'added' ? 'accent-emerald-600' : 'accent-rose-600'" />
              <code class="break-all text-sm">{{ id }}</code>
            </label>
          </div>
        </section>
        <CatalogVisibilityPreview :account-id="selected.id" :checked-at="selected.checked_at" :models="chosen.added" />
        <p v-if="chosen.removed.length" class="text-sm text-rose-700 dark:text-rose-400">移除后，此账号将不再接收对应模型的请求。</p>
      </div>
      <template #footer>
        <div class="flex flex-wrap items-center justify-end gap-3">
          <span class="mr-auto text-sm tabular-nums text-gray-600 dark:text-gray-300" aria-live="polite">新增 {{ chosen.added.length }} · 移除 {{ chosen.removed.length }}</span>
          <button class="btn btn-secondary" @click="selected = null">取消</button>
          <button class="btn btn-primary" :disabled="busy || !hasSelection" @click="act(selected, true)">同步所选</button>
        </div>
      </template>
    </BaseDialog>
  </section>
</template>

<script setup lang="ts">
import { computed, onMounted, ref } from 'vue'
import BaseDialog from '@/components/common/BaseDialog.vue'
import Icon from '@/components/icons/Icon.vue'
import { businessMonitorAPI, type CatalogAccount } from '@/api/admin/businessMonitor'
import { businessTime } from './businessMonitorFormatting'
import CatalogDelta from './CatalogDelta.vue'
import CatalogVisibilityPreview from './CatalogVisibilityPreview.vue'

const rows = ref<CatalogAccount[]>([])
const selected = ref<CatalogAccount | null>(null)
const chosen = ref<{ added: string[], removed: string[] }>({ added: [], removed: [] })
const hasSelection = computed(() => chosen.value.added.length + chosen.value.removed.length > 0)
const selectionGroups = computed(() => (['added', 'removed'] as const).map(key => {
  const ids = selected.value?.[key] || []
  return { key, ids, label: key === 'added' ? '新增' : '移除', all: chosen.value[key].length === ids.length }
}).filter(group => group.ids.length))
function openSelection(account: CatalogAccount) {
  chosen.value = { added: [], removed: [] }
  selected.value = account
}
const view = ref<'pending' | 'history' | 'error' | 'all'>('pending')
const search = ref('')
const error = ref('')
const notice = ref('')
const loading = ref(false)
const working = ref<number | null>(null)
const syncing = ref(false)
const busy = computed(() => loading.value || working.value !== null)
const pending = (a: CatalogAccount) => a.status === 'ok' && Boolean(a.added?.length || a.removed?.length)
const abnormal = (a: CatalogAccount) => a.status === 'failed' || a.status === 'incomplete'
const filters = computed(() => [
  { id: 'pending', label: '待同步', count: rows.value.filter(pending).length },
  { id: 'history', label: '近 7 天变动', count: rows.value.filter(a => a.changes?.length).length },
  { id: 'error', label: '探测异常', count: rows.value.filter(abnormal).length },
  { id: 'all', label: '全部账号', count: rows.value.length }
] as const)
const visible = computed(() => {
  const term = search.value.toLowerCase()
  return rows.value.filter(a => {
    if (view.value === 'pending' && !pending(a)) return false
    if (view.value === 'error' && !abnormal(a)) return false
    if (view.value === 'history' && !a.changes?.length) return false
    const names = view.value === 'history'
      ? a.changes?.flatMap(c => [...(c.added || []), ...(c.removed || [])])
      : [...(a.added || []), ...(a.removed || []), ...(a.protected || []), ...(a.paused || [])]
    return !term || [a.name, a.platform, '#' + a.id, ...(names || [])].some(v => v.toLowerCase().includes(term))
  }).sort((a, b) => {
    if (view.value === 'history') return (b.changes?.[0]?.at || '').localeCompare(a.changes?.[0]?.at || '')
    return Number(pending(b)) - Number(pending(a)) || Number(abnormal(b)) - Number(abnormal(a)) || a.name.localeCompare(b.name, 'zh-CN')
  })
})
async function load() {
  if (busy.value) return
  error.value = notice.value = ''
  loading.value = true
  try { rows.value = await businessMonitorAPI.getCatalog() }
  catch { error.value = '模型变动读取失败，请重试。' }
  finally { loading.value = false }
}
async function act(account: CatalogAccount, sync: boolean) {
  if (busy.value || (sync && (!hasSelection.value || selected.value?.id !== account.id))) return
  const selection = { checked_at: account.checked_at, added: [...chosen.value.added], removed: [...chosen.value.removed] }
  selected.value = null
  working.value = account.id
  syncing.value = sync
  error.value = notice.value = ''
  try {
    const updated = sync ? await businessMonitorAPI.syncCatalog(account.id, selection) : await businessMonitorAPI.probeCatalog(account.id)
    rows.value = rows.value.map(a => a.id === account.id ? updated : a)
    if (abnormal(updated)) error.value = account.name + ' 未获取完整模型列表，已保留原配置。'
    else notice.value = account.name + (sync ? ` 已同步，新增 ${selection.added.length} 项，移除 ${selection.removed.length} 项` : ' 已重新探测')
  } catch (e) {
    error.value = e && typeof e === 'object' && 'message' in e ? String(e.message) : '操作未完成，请刷新列表后重试。'
    try { rows.value = await businessMonitorAPI.getCatalog() } catch { /* keep the last preview */ }
  } finally { working.value = null }
}
onMounted(load)
</script>
