<template>
  <AppLayout>
    <div class="business-monitor mx-auto max-w-[1600px] space-y-6">
      <header class="flex flex-wrap items-start justify-between gap-4">
        <div>
          <h1 class="text-2xl font-bold text-gray-900 dark:text-white">经营监测</h1>
          <nav class="mt-3 flex gap-5 text-sm font-medium" aria-label="经营监测">
            <a href="#overview" :aria-current="!showModels ? 'page' : undefined" class="border-b-2 py-2" :class="!showModels ? activeTab : inactiveTab">经营概览</a>
            <a href="#models" :aria-current="showModels ? 'page' : undefined" class="border-b-2 py-2" :class="showModels ? activeTab : inactiveTab">模型变动</a>
          </nav>
        </div>
        <button v-if="!showModels" class="btn btn-primary min-h-[44px]" :disabled="busy" @click="refreshToday">
          {{ refreshing ? '正在刷新…' : '刷新今日数据' }}
        </button>
      </header>

      <BusinessCatalogPanel v-if="showModels" />
      <template v-else>
      <section class="card flex flex-wrap items-end justify-between gap-4 p-5">
        <div class="flex flex-wrap items-end gap-4">
          <div>
            <span class="mb-2 block font-medium">统计周期</span>
            <div class="flex rounded-lg bg-gray-100 p-1 dark:bg-dark-700" aria-label="统计周期">
              <button v-for="item in periods" :key="item.value" class="rounded-md px-5 py-2" :class="period === item.value ? 'bg-white font-semibold text-primary-600 shadow-sm dark:bg-dark-600' : 'text-gray-600 dark:text-gray-300'" :aria-pressed="period === item.value" :disabled="busy" @click="selectPeriod(item.value)">{{ item.label }}</button>
            </div>
          </div>
          <label class="block">
            <span class="mb-2 block font-medium">日期／周期内任一天</span>
            <input v-model="date" type="date" class="input min-h-[44px]" :max="today" :disabled="busy" @change="loadReport()" />
          </label>
          <button class="btn btn-secondary min-h-[44px]" :disabled="busy" @click="loadReport()">查看报表</button>
        </div>
        <div class="text-sm leading-6 text-gray-500 dark:text-gray-400">
          <p>后台每5分钟采样 · 北京时间日终结算</p>
          <p>查看历史不查询上游 · 人民币／美元按1:1记账</p>
        </div>
      </section>

      <div v-if="error" role="alert" class="rounded-xl border border-red-200 bg-red-50 p-4 text-red-700 dark:border-red-800 dark:bg-red-950/30 dark:text-red-300">{{ error }}</div>
      <div v-if="loading && !report" class="card p-12 text-center text-gray-500">正在读取经营报表…</div>

      <template v-if="report">
        <div class="flex flex-wrap items-center justify-between gap-3 text-sm text-gray-500 dark:text-gray-400">
          <p>{{ rangeLabel }} · {{ report.finalized ? '已保存日终结果' : '截至当前的估算' }} · 计算于 {{ businessTime(report.as_of) }}</p>
          <p>用量历史始于 {{ report.coverage_start ? businessTime(report.coverage_start) : '尚无记录' }}</p>
        </div>
        <p v-if="report.pending_day" role="status" data-testid="pending-day" class="rounded-xl bg-amber-50 px-4 py-3 text-sm text-amber-900 dark:bg-amber-900/25 dark:text-amber-200">
          {{ report.pending_day }} 日结中，当前显示暂估数据。{{ pollingStopped ? '请稍后点击「查看报表」。' : '结算完成后自动更新。' }}
        </p>
        <p v-if="noArchive" role="status" class="rounded-xl bg-gray-50 p-4 text-sm text-gray-600 dark:bg-dark-800 dark:text-gray-300">所选日期暂无日报，暂时无法统计。</p>
        <p v-else class="text-sm text-gray-500 dark:text-gray-400" data-testid="estimate-coverage">
          成本已覆盖 {{ businessMoney(report.summary.estimate.revenue) }} 消费（{{ businessCoverage(report.summary.estimate, report.summary.revenue) }}）。
          <span v-if="report.summary.estimate.uncovered_requests || report.summary.estimate.uncovered_revenue">另有 {{ businessMoney(report.summary.estimate.uncovered_revenue) }} / {{ report.summary.estimate.uncovered_requests }} 次未纳入毛利估算。</span>
        </p>

        <section class="grid grid-cols-2 gap-4 xl:grid-cols-4">
          <article v-for="metric in metrics" :key="metric.label" class="card p-5">
            <p class="text-base text-gray-600 dark:text-gray-300">{{ metric.label }}</p>
            <p class="my-3 break-all text-2xl font-bold tabular-nums" :class="metric.negative ? 'text-red-600 dark:text-red-400' : 'text-gray-900 dark:text-white'">{{ metric.value }}</p>
            <p class="text-sm leading-6 text-gray-500 dark:text-gray-400">{{ metric.help }}</p>
          </article>
        </section>
        <p v-if="report.summary.test_costs?.runs" data-testid="test-costs" class="flex flex-wrap items-center gap-x-3 gap-y-1 text-sm text-gray-600 dark:text-gray-300">
          <strong>后台实测 {{ report.summary.test_costs.runs }} 次</strong>
          <span>定时 {{ report.summary.test_costs.runs - report.summary.test_costs.manual_runs }} 次 · 手动 {{ report.summary.test_costs.manual_runs }} 次</span>
          <span v-if="report.summary.test_costs.priced_runs">已计入成本 {{ businessMoney(report.summary.test_costs.estimated_cost) }}</span>
          <span v-if="report.summary.test_costs.runs > report.summary.test_costs.priced_runs" class="text-amber-700 dark:text-amber-300">
            {{ report.summary.test_costs.runs - report.summary.test_costs.priced_runs }} 次未核价
          </span>
        </p>
        <p v-if="report.summary.subscription_usage" class="text-sm text-gray-500">套餐用量 {{ businessMoney(report.summary.subscription_usage) }}，不计入按次消费毛利。</p>

        <details class="space-y-5" data-testid="reconciliation-details">
          <summary class="cursor-pointer text-base font-medium text-gray-600 dark:text-gray-300">查看渠道明细与余额核对</summary>
          <p class="text-sm text-gray-500">已采样钱包消耗 {{ businessMoney(report.summary.balance_cost) }} · 异常线索 {{ report.summary.anomaly_count }}。余额核对独立展示，不影响上方估算。</p>
          <p class="text-sm leading-6 text-gray-500 dark:text-gray-400">偏差 = 钱包整体消耗 − 估算成本。后台实测仅计入有用量和有效价格的成功任务。用户自测已计入客户消费。</p>

        <section class="card overflow-hidden">
          <div class="border-b border-gray-100 px-5 py-5 dark:border-dark-600">
            <h2 class="text-lg font-semibold">渠道经营明细</h2>
            <p class="mt-2 text-sm leading-6 text-gray-500 dark:text-gray-400">同一钱包合并统计。未关联渠道且暂无收支的钱包可在「上游余额」查看。</p>
          </div>
          <div class="overflow-x-auto">
            <table class="w-full text-left text-base">
              <thead class="bg-gray-50 text-sm text-gray-500 dark:bg-dark-800 dark:text-gray-400"><tr>
                <th class="px-5 py-4">上游／状态</th><th class="px-4 py-4">客户消费</th><th class="px-4 py-4">估算成本</th><th class="px-4 py-4">钱包整体消耗</th><th class="px-4 py-4">估算毛利</th><th class="px-4 py-4">偏差／提醒阈值</th><th class="px-5 py-4">入账调整</th>
              </tr></thead>
              <tbody class="divide-y divide-gray-100 dark:divide-dark-600">
                <template v-for="wallet in report.wallets" :key="wallet.key">
                  <tr class="align-top">
                    <td class="min-w-[240px] px-5 py-4"><p class="font-semibold">{{ wallet.name || wallet.base_url }}</p><p class="mt-1 break-all text-sm text-gray-500">{{ wallet.base_url }}</p><div class="mt-2 flex flex-wrap gap-2"><span class="rounded-full px-2.5 py-1 text-sm" :class="statusClass(wallet.status)">{{ statusText(wallet.status) }}</span><span class="rounded-full bg-gray-100 px-2.5 py-1 text-sm text-gray-600 dark:bg-dark-700 dark:text-gray-300">{{ wallet.account_ids?.length || 0 }} 个渠道</span></div></td>
                    <td class="whitespace-nowrap px-4 py-4 tabular-nums">{{ businessMoney(wallet.revenue) }}<p v-if="wallet.estimate.uncovered_requests" class="mt-2 text-sm text-gray-500">未覆盖 {{ businessMoney(wallet.estimate.uncovered_revenue) }} / {{ wallet.estimate.uncovered_requests }} 次</p></td>
                    <td class="whitespace-nowrap px-4 py-4 tabular-nums">
                      {{ estimateMoney(wallet.estimate.cost) }}
                      <p v-if="wallet.test_costs?.runs" class="mt-1 text-xs text-gray-500 dark:text-gray-400">{{ testCostLabel(wallet.test_costs) }}</p>
                    </td>
                    <td class="whitespace-nowrap px-4 py-4 tabular-nums">{{ businessMoney(wallet.balance_cost) }}<p class="mt-2 text-sm text-gray-500">{{ businessMoney(wallet.balance_start) }} → {{ businessMoney(wallet.balance_end) }}</p></td>
                    <td class="whitespace-nowrap px-4 py-4 font-semibold tabular-nums" :class="(wallet.estimate.gross_profit ?? 0) < 0 ? 'text-red-600' : ''">{{ estimateMoney(wallet.estimate.gross_profit) }}</td>
                    <td class="whitespace-nowrap px-4 py-4 tabular-nums"><span :class="{ 'font-semibold text-red-600 dark:text-red-400': wallet.status === 'overspend' }">{{ signedMoney(wallet.deviation) }}</span><p class="mt-2 text-sm text-gray-500">提醒阈值 {{ businessMoney(wallet.tolerance) }}</p></td>
                    <td class="min-w-[150px] px-5 py-4"><p>{{ businessMoney(wallet.credits) }}</p><p class="mt-1 text-sm text-gray-500">{{ wallet.credit_override == null ? '自动推测净入账' : '已人工修正' }}</p><button v-if="canAdjust && wallet.base_url" :disabled="busy || saving" class="mt-2 text-sm font-medium text-primary-600 hover:underline" @click="openAdjustment(wallet)">修正金额</button></td>
                  </tr>
                  <tr><td colspan="7" class="px-5 pb-4 text-sm leading-6 text-gray-500 dark:text-gray-400"><div class="flex flex-wrap gap-x-5 gap-y-1"><span>余额采样 {{ businessTime(wallet.start_sample_at) }} → {{ businessTime(wallet.last_sample_at) }}</span><span>{{ rateText(wallet.rate_status) }}</span></div></td></tr>
                  <tr v-if="wallet.cost_basis?.length"><td colspan="7" class="px-5 pb-4 text-sm leading-6 text-gray-500 dark:text-gray-400"><details><summary class="cursor-pointer">查看倍率和采样详情</summary><p v-for="message in wallet.messages || []" :key="message" class="mt-1">{{ message }}</p><p v-for="rate in walletProbeRates(wallet)" :key="rate" class="mt-1">{{ rate }}</p></details></td></tr>
                </template>
                <tr v-if="!report.wallets?.length"><td colspan="7" class="p-10 text-center text-gray-500">本期暂无关联渠道或收支记录。</td></tr>
              </tbody>
            </table>
          </div>
        </section>

        <div class="grid gap-6 xl:grid-cols-2">
          <section class="card p-5">
            <h2 class="text-lg font-semibold">倍率变动记录</h2>
            <p class="mt-2 text-sm leading-6 text-gray-500">记录检测到变化的时间；首次读取建立基线，不记作变更。</p>
            <ul class="mt-4 max-h-96 space-y-4 overflow-auto">
              <li v-for="change in report.rate_changes || []" :key="change.id" class="rounded-lg bg-gray-50 p-4 dark:bg-dark-800">
                <div class="flex flex-wrap justify-between gap-2"><span class="font-medium">{{ change.account_name }}</span><time class="text-sm text-gray-500">{{ businessTime(change.observed_at) }}</time></div>
                <p class="mt-2"><span class="mr-2 text-sm text-gray-500">{{ change.kind === 'site' ? '本站分组' : '上游渠道' }}</span><span class="font-mono">{{ change.old_rate }} → {{ change.new_rate }}</span></p>
              </li>
              <li v-if="!report.rate_changes?.length" class="py-8 text-center text-gray-500">此区间尚无倍率变动记录</li>
            </ul>
          </section>
          <section class="card p-5">
            <h2 class="text-lg font-semibold">充值与签到线索</h2>
            <p class="mt-2 text-sm leading-6 text-gray-500">余额正向变化只作入账推测，可能包含同时消费的影响。人工修正填写当日净入账总额。</p>
            <ul class="mt-4 max-h-96 space-y-4 overflow-auto">
              <li v-for="credit in report.credits || []" :key="credit.id" class="rounded-lg bg-gray-50 p-4 dark:bg-dark-800">
                <div class="flex flex-wrap justify-between gap-2"><span class="break-all font-medium">{{ walletName(credit.wallet_key) }}</span><time class="text-sm text-gray-500">{{ businessTime(credit.observed_at) }}</time></div>
                <p class="mt-2"><strong class="text-emerald-600">+{{ businessMoney(credit.amount) }}</strong><span class="ml-3 text-sm text-gray-500">{{ credit.kind.startsWith('checkin') || credit.kind === 'gift' ? '疑似签到／赠送' : '疑似充值' }}{{ credit.confirmed ? ' · 当日金额已修正' : '' }}</span></p>
              </li>
              <li v-if="!report.credits?.length" class="py-8 text-center text-gray-500">此区间未捕捉到余额正向变动</li>
            </ul>
          </section>
        </div>

        </details>

      <details class="card p-5"><summary class="cursor-pointer text-lg font-semibold">上游余额</summary><div class="mt-4">
        <div class="flex flex-wrap items-center justify-between gap-3">
          <div><p class="mt-1 text-sm text-gray-500">仅站点所有者可见 · 原币种展示 · 最多复用15秒 · {{ balances ? businessTime(balances.generatedAt) : '尚未读取' }}</p></div>
          <button class="btn btn-secondary min-h-[44px]" :disabled="balanceLoading" @click="loadBalances">{{ balanceLoading ? '正在读取…' : '刷新余额' }}</button>
        </div>
        <p v-if="balanceError" role="alert" class="mt-3 text-red-600">{{ balanceError }}</p>
        <div v-if="balances" class="mt-4 grid gap-3 sm:grid-cols-2 xl:grid-cols-3">
          <article v-for="account in balances.accounts" :key="account.id" class="rounded-lg border border-gray-100 p-4 dark:border-dark-600">
            <div class="flex items-center justify-between gap-2"><h3 class="font-medium">{{ account.name }}</h3><span class="text-sm" :class="account.status === 'ready' ? 'text-emerald-600' : 'text-amber-700 dark:text-amber-400'">{{ balanceStatus(account.status) }}</span></div>
            <p class="mt-2 text-xl font-semibold tabular-nums">{{ balanceMoney(account.currency, account.balance) }}</p>
            <p class="mt-1 text-sm text-gray-500">{{ account.planName || '账户余额' }} · 预警线 {{ balanceMoney(account.currency, account.threshold) }}</p>
            <p class="mt-1 break-all text-sm text-gray-500">{{ account.baseUrl }}</p>
          </article>
        </div>
      </div></details>

        <section class="card overflow-hidden">
          <div class="flex flex-wrap items-center justify-between gap-3 px-5 py-5"><h2 class="text-lg font-semibold">每日经营汇总</h2><button v-if="report.daily.length > 31" class="text-primary-600" @click="showAllDays = !showAllDays">{{ showAllDays ? '收起' : `查看全部 ${report.daily.length} 天` }}</button></div>
          <div class="overflow-x-auto"><table class="w-full whitespace-nowrap text-left">
            <thead class="bg-gray-50 text-sm text-gray-500 dark:bg-dark-800"><tr><th class="px-5 py-3">日期</th><th class="px-5 py-3">客户消费</th><th class="px-5 py-3">估算成本</th><th class="px-5 py-3">估算毛利</th><th class="px-5 py-3">钱包整体消耗</th><th class="px-5 py-3">覆盖情况</th></tr></thead>
            <tbody class="divide-y divide-gray-100 dark:divide-dark-600"><tr v-for="day in visibleDays" :key="day.date">
              <td class="px-5 py-4"><button class="font-medium text-primary-600" @click="viewDay(day.date)">{{ day.date }}</button><span v-if="day.date === report.pending_day" class="ml-2 text-sm text-amber-700 dark:text-amber-300">日结中</span></td>
              <td class="px-5 py-4">{{ businessMoney(day.revenue) }}<p v-if="day.estimate.uncovered_requests" class="mt-1 text-sm text-gray-500">未覆盖 {{ businessMoney(day.estimate.uncovered_revenue) }}</p></td>
              <td class="px-5 py-4">
                {{ estimateMoney(day.estimate.cost) }}
                <p v-if="day.test_costs?.runs" class="mt-1 text-xs text-gray-500 dark:text-gray-400">{{ testCostLabel(day.test_costs) }}</p>
              </td>
              <td class="px-5 py-4" :class="(day.estimate.gross_profit ?? 0) < 0 ? 'text-red-600' : ''">{{ estimateMoney(day.estimate.gross_profit) }}</td>
              <td class="px-5 py-4">{{ businessMoney(day.balance_cost) }}</td><td class="px-5 py-4 text-sm text-gray-500">{{ businessCoverage(day.estimate, day.revenue) }}</td>
            </tr><tr v-if="!visibleDays.length"><td colspan="6" class="p-8 text-center text-gray-500">尚无每日汇总，历史用量正在按日整理。</td></tr></tbody>
          </table></div>
        </section>
        <p class="pb-4 text-sm leading-7 text-gray-500 dark:text-gray-400">毛利按已覆盖消费减对应成本估算；缺少倍率的用量单列。人民币／美元按1:1记账，不含服务器等固定开支。</p>
      </template>

      <div v-if="adjusting" class="fixed inset-0 z-50 flex items-center justify-center bg-black/40 p-4" role="dialog" aria-modal="true" aria-labelledby="adjustment-title" @click.self="!saving && (adjusting = null)">
        <form class="card w-full max-w-lg space-y-5 p-6" @submit.prevent="saveAdjustment(false)">
          <h2 id="adjustment-title" class="text-xl font-semibold">修正当日净入账</h2>
          <p class="break-all text-gray-500">{{ adjusting.name }} · {{ adjustmentDay }}</p>
          <label class="block"><span class="mb-2 block font-medium">净入账总额</span><input v-model="adjustAmount" class="input" type="number" step="0.00000001" min="-10000000" max="10000000" required /><span class="mt-2 block text-sm leading-6 text-gray-500">填写当天充值、赠送等净入账总额，保存后替换自动推测金额。无入账填 0。</span></label>
          <label class="block"><span class="mb-2 block font-medium">备注</span><input v-model="adjustNote" class="input" maxlength="200" placeholder="例如：今日充值20元" /></label>
          <p v-if="adjustError" class="text-red-600" role="alert">{{ adjustError }}</p>
          <div class="flex flex-wrap justify-end gap-3"><button type="button" class="btn btn-secondary" :disabled="saving" @click="adjusting = null">取消</button><button type="button" class="btn btn-secondary" :disabled="saving" @click="saveAdjustment(true)">恢复自动推测</button><button class="btn btn-primary" :disabled="saving">{{ saving ? '保存中…' : '保存并重算' }}</button></div>
        </form>
      </div>
      </template>
    </div>
  </AppLayout>
</template>

<script setup lang="ts">
import { computed, onMounted, onBeforeUnmount, ref } from 'vue'
import AppLayout from '@/components/layout/AppLayout.vue'
import BusinessCatalogPanel from './BusinessCatalogPanel.vue'
import { businessMonitorAPI, type BusinessPeriod, type BusinessReport, type BusinessWallet, type BusinessBalanceSnapshot, type BusinessTestCosts } from '@/api/admin/businessMonitor'
import { businessMoney, businessTime, shanghaiDay, businessCoverage, estimateMoney } from './businessMonitorFormatting'

const periods: { value: BusinessPeriod; label: string }[] = [{ value: 'day', label: '日' }, { value: 'week', label: '周' }, { value: 'month', label: '月' }, { value: 'year', label: '年' }]
const showModels = ref(window.location.hash === '#models')
const activeTab = 'border-primary-600 text-primary-600 dark:text-primary-400'
const inactiveTab = 'border-transparent text-gray-500 hover:text-gray-800 dark:text-gray-400 dark:hover:text-white'
const period = ref<BusinessPeriod>('day')
const today = ref(shanghaiDay())
const date = ref(today.value)
const report = ref<BusinessReport | null>(null)
const balances = ref<BusinessBalanceSnapshot | null>(null)
const balanceLoading = ref(false)
const balanceError = ref('')
const loading = ref(false)
const refreshing = ref(false)
const error = ref('')
const showAllDays = ref(false)
const busy = computed(() => loading.value || refreshing.value)
const noArchive = computed(() => {
  const r = report.value
  return !!r && r.period === 'day' && r.date < today.value && !r.finalized && !r.pending_day &&
    !r.daily.length && !r.wallets.length && !r.summary.revenue
})
const canAdjust = computed(() => period.value === 'day' && report.value?.period === 'day' &&
  report.value.date === date.value && !error.value)
const rangeLabel = computed(() => {
  if (!report.value) return ''
  const start = shanghaiDay(new Date(report.value.start))
  const end = shanghaiDay(new Date(new Date(report.value.end).getTime() - 1))
  return start === end ? start : `${start} 至 ${end}`
})
const metrics = computed(() => {
  const s = report.value?.summary
  if (!s) return []
  const e = s.estimate
  const coverage = businessCoverage(e, s.revenue)
  return [
    { label: '客户消费额', value: noArchive.value ? '—' : businessMoney(s.revenue), help: '用户账户实际扣费合计', negative: false },
    { label: '估算成本', value: estimateMoney(e.cost), help: `已覆盖 ${businessMoney(e.revenue)} 消费 · ${coverage}`, negative: false },
    { label: '估算毛利', value: estimateMoney(e.gross_profit), help: '已覆盖消费减对应成本', negative: (e.gross_profit ?? 0) < 0 },
    { label: '估算毛利率', value: e.gross_profit != null && e.revenue > 0 ? `${(e.gross_profit / e.revenue * 100).toFixed(1)}%` : '暂无数据', help: '按已覆盖消费计算', negative: (e.gross_profit ?? 0) < 0 }
  ]
})
const visibleDays = computed(() => {
  const days = [...(report.value?.daily || [])].sort((a, b) => b.date.localeCompare(a.date))
  return showAllDays.value ? days : days.slice(0, 31)
})
function testCostLabel(c: BusinessTestCosts) {
  const priced = c.priced_runs ? `含实测 ${businessMoney(c.estimated_cost)}` : '后台实测'
  const missing = c.runs - c.priced_runs
  return missing ? `${priced} · ${missing} 次未核价` : `${priced} · ${c.runs} 次`
}
function signedMoney(value: number | null): string {
  if (value == null || !Number.isFinite(value)) return '—'
  const sign = Math.abs(value) < 0.00005 ? '' : value > 0 ? '+' : '−'
  return sign + businessMoney(Math.abs(value))
}
function messageOf(e: unknown): string { return e && typeof e === 'object' && 'message' in e ? String(e.message) : '读取失败，请稍后重试' }
const pollingStopped = ref(false)
let settlementTimer: ReturnType<typeof setTimeout> | undefined
let midnightTimer: ReturnType<typeof setTimeout> | undefined
let sequence = 0
let disposed = false
let pollCount = 0

function scheduleMidnight(asOf: string) {
  const now = Date.parse(asOf)
  if (!Number.isFinite(now)) return
  clearTimeout(midnightTimer)
  today.value = shanghaiDay(new Date(now))
  const next = Date.parse(today.value + 'T00:00:00+08:00') + 86400000
  midnightTimer = setTimeout(() => {
    const previous = today.value
    scheduleMidnight(new Date(next).toISOString())
    // Retain the selected date, including when its adjustment dialog is open.
    if (!busy.value && date.value === previous) void loadReport()
  }, next - now + 250)
}

function scheduleSettlement() {
  const pending = report.value?.pending_day
  if (!pending || disposed) return
  pollingStopped.value = pollCount >= 10
  if (pollingStopped.value) return
  const selected = date.value
  const range = period.value
  settlementTimer = setTimeout(() => {
    if (disposed || selected !== date.value || range !== period.value || pending !== report.value?.pending_day) return
    pollCount++
    void loadReport('poll')
  }, 30000)
}

async function loadReport(mode: 'view' | 'today' | 'poll' = 'view') {
  if (disposed || (!date.value && mode !== 'today')) return
  const seq = ++sequence
  const range = mode === 'today' ? 'day' : period.value
  const selected = mode === 'today' ? today.value : date.value
  clearTimeout(settlementTimer)
  if (mode !== 'poll') {
    pollCount = 0
    pollingStopped.value = false
    loading.value = mode === 'view'
    refreshing.value = mode === 'today'
    error.value = ''
    if (mode === 'view' && (report.value?.period !== range || (range === 'day' && report.value.date !== selected))) {
      report.value = null
    }
  }
  try {
    const result = await businessMonitorAPI.getReport(range, selected)
    if (disposed || seq !== sequence) return
    scheduleMidnight(result.as_of)
    period.value = range
    date.value = selected
    report.value = result
    error.value = ''
  } catch (e) {
    if (disposed || seq !== sequence) return
    error.value = messageOf(e)
    // A previous date's wallets must never appear under a failed new query.
    if (mode === 'view' && (report.value?.period !== range || report.value?.date !== selected)) report.value = null
  } finally {
    if (!disposed && seq === sequence) {
      loading.value = refreshing.value = false
      scheduleSettlement()
    }
  }
}
async function selectPeriod(value: BusinessPeriod) { period.value = value; showAllDays.value = false; await loadReport() }
async function viewDay(value: string) { period.value = 'day'; date.value = value; await loadReport() }
async function refreshToday() { await loadReport('today') }
function balanceStatus(status: string): string { return ({ ready: '正常', low: '余额偏低', error: '查询失败', waiting: '等待凭据' } as Record<string, string>)[status] || '待检查' }
function balanceMoney(currency: string, value: number | null): string {
  if (value == null || !Number.isFinite(value)) return '—'
  return `${currency || '$'}${value.toLocaleString('zh-CN', { minimumFractionDigits: 2, maximumFractionDigits: 4 })}`
}
async function loadBalances() {
  if (balanceLoading.value) return
  balanceLoading.value = true; balanceError.value = ''
  try { balances.value = await businessMonitorAPI.getBalances() }
  catch (e) { balanceError.value = messageOf(e) }
  finally { balanceLoading.value = false }
}
function statusText(status: string): string { return ({ ok: '范围内', partial: '估算', overspend: '消耗偏高', loss: '疑似亏损', uncovered: '未覆盖余额', excluded: '未覆盖成本' } as Record<string, string>)[status] || '待检查' }
function statusClass(status: string): string {
  if (status === 'ok') return 'bg-emerald-50 text-emerald-700 dark:bg-emerald-900/30 dark:text-emerald-300'
  if (status === 'loss' || status === 'overspend') return 'bg-red-50 text-red-700 dark:bg-red-900/30 dark:text-red-300'
  return 'bg-amber-50 text-amber-800 dark:bg-amber-900/30 dark:text-amber-300'
}
function rateText(status: string): string { return ({ ok: '倍率探测有效', fresh: '倍率探测有效', stale: '倍率探测已过期', failed: '倍率探测失败', invalid: '倍率探测数据不完整', unsupported: '上游不支持倍率探测', missing: '尚无倍率探测结果', mixed: '部分倍率需核查', unknown: '倍率状态未知' } as Record<string, string>)[status] || '倍率待确认' }
function walletProbeRates(wallet: BusinessWallet): string[] {
  return [...new Set((wallet.cost_basis || []).map(b => `${b.account_name}${b.usage_kind === 'image' ? ' [绘图]' : b.usage_kind === 'video' ? ' [视频]' : ''}：${b.excluded ? '未覆盖成本' : b.probe_rate == null ? '未覆盖成本' : b.probe_rate.toFixed(4)}`))]
}
function walletName(key: string): string { return report.value?.wallets.find(w => w.key === key)?.name || key }
const adjusting = ref<BusinessWallet | null>(null)
const adjustmentDay = ref('')
const adjustAmount = ref<number | string>(0)
const adjustNote = ref('')
const saving = ref(false)
const adjustError = ref('')
function openAdjustment(wallet: BusinessWallet) {
  if (!canAdjust.value || !report.value || busy.value) return
  adjusting.value = wallet
  adjustmentDay.value = report.value.date
  adjustAmount.value = wallet.credit_override ?? wallet.credits
  adjustNote.value = wallet.credit_note || ''
  adjustError.value = ''
}
async function saveAdjustment(clear: boolean) {
  if (!adjusting.value || saving.value) return
  const amount = clear ? null : Number(adjustAmount.value)
  if (!clear && (adjustAmount.value === '' || !Number.isFinite(amount))) { adjustError.value = '请填写有效金额'; return }
  saving.value = true; adjustError.value = ''
  try {
    await businessMonitorAPI.setCreditOverride(adjusting.value.key, adjustmentDay.value, amount, adjustNote.value)
    if (disposed) return
    adjusting.value = null
    await viewDay(adjustmentDay.value)
  } catch (e) { adjustError.value = messageOf(e) }
  finally { saving.value = false }
}
function updateTab() {
  showModels.value = window.location.hash === '#models'
  if (!showModels.value && !report.value && !loading.value) { void loadReport(); void loadBalances() }
}
onMounted(() => { window.addEventListener('hashchange', updateTab); updateTab() })
onBeforeUnmount(() => {
  window.removeEventListener('hashchange', updateTab)
  disposed = true
  clearTimeout(settlementTimer)
  clearTimeout(midnightTimer)
})
</script>

<style scoped>
.business-monitor { font-size: 16px; }
th, td { vertical-align: top; }
</style>
