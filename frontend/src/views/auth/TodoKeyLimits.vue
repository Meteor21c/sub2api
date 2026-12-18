<template>
  <div class="limits">
    <p v-if="limits.length === 0">此密钥未设单独的消费上限，费用按账号规则结算。</p>
    <template v-else>
      <div v-for="row in limits" :key="row.period" class="meter">
        <div class="line">
          <span>{{ labels[row.period] }} {{ usd(row.limit) }}</span>
          <b>已用 {{ percent(row) }}</b>
        </div>
        <progress :value="Math.min(row.used, row.limit)" :max="row.limit" :aria-label="labels[row.period]" />
        <div class="line">
          <span>已用 {{ usd(row.used) }} · 剩余 {{ usd(Math.max(0, row.limit - row.used)) }}</span>
          <span v-if="row.period === 'total'">不自动重置</span>
          <span v-else-if="row.resetAt">{{ date(row.resetAt) }} 重置</span>
          <span v-else>本期尚未开始</span>
        </div>
      </div>
      <p>限额统计这把密钥的全部使用，账户余额另计。</p>
    </template>
  </div>
</template>

<script setup lang="ts">
const labels = { total: '累计上限', '5h': '5 小时上限', '1d': '每日上限', '7d': '7 天上限' }
export type TodoLimit = { period: keyof typeof labels; used: number; limit: number; resetAt?: string }
defineProps<{ limits: TodoLimit[] }>()
const money = new Intl.NumberFormat('zh-CN', { minimumFractionDigits: 2, maximumFractionDigits: 8 })
const usd = (n: number) => '$' + money.format(n)
const date = (at: string) => new Date(at).toLocaleString('zh-CN', {
  month: 'numeric', day: 'numeric', hour: '2-digit', minute: '2-digit', hour12: false
})
function percent(row: TodoLimit) {
  const n = row.used / row.limit * 100
  if (n > 0 && n < 0.01) return '<0.01%'
  if (n < 100 && n > 99.99) return '>99.99%'
  return +n.toFixed(2) + '%'
}
</script>

<style scoped>
.limits{display:grid;gap:12px;color:var(--soft);font-size:12px;font-variant-numeric:tabular-nums}
.line{display:flex;justify-content:space-between;gap:2px 10px;flex-wrap:wrap}
.line:first-child{font-size:13px;color:var(--ink);font-weight:550}
b{color:var(--link);font-weight:600}
progress{appearance:none;width:100%;height:6px;display:block;border:0;border-radius:6px;overflow:hidden;background:var(--line);color:var(--link);margin:6px 0}
progress::-webkit-progress-bar{background:var(--line)}
progress::-webkit-progress-value{background:var(--link);border-radius:6px}
progress::-moz-progress-bar{background:var(--link);border-radius:6px}
</style>
