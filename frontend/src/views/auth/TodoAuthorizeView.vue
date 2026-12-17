<template>
  <main class="todo-auth">
    <section aria-labelledby="todo-title" :aria-busy="loading || busy">
      <header>
        <div class="symbol">
          <svg aria-hidden="true" width="32" height="32" viewBox="0 0 32 32" fill="none" stroke="currentColor" stroke-width="1.9" stroke-linejoin="round" stroke-linecap="round">
            <path d="m15 6 2.5 8.5L26 17l-8.5 2.5L15 28l-2.5-8.5L4 17l8.5-2.5L15 6ZM24 3v7m-3.5-3.5h7" />
          </svg>
        </div>
        <span>流星 API</span>
        <h1 id="todo-title">连接流星日程</h1>
        <p v-if="auth.user?.email">{{ auth.user.email }}</p>
      </header>
      <p v-if="loading" class="note" role="status">正在读取可用分组…</p>
      <div v-else-if="!valid" class="note" role="alert">
        <p>授权链接无效或已过期。请返回流星日程重新登录。</p>
        <button type="button" @click="load">重新检查</button>
      </div>
      <form v-else @submit.prevent="decide(true)">
        <div class="fields">
          <label v-if="groups.length">计费分组
            <select v-model="groupID" :disabled="busy" @change="loadModels">
              <option v-for="g in groups" :key="g.id" :value="g.id">{{ g.name }}</option>
            </select>
          </label>
          <p v-else role="status">当前账号暂无可用分组，请先在流星 API 开通分组。</p>
          <p v-if="reading" role="status">正在读取分组模型…</p>
          <template v-else-if="models.length">
            <label>默认模型
              <select v-model="model" :disabled="busy">
                <option v-for="name in models" :key="name" :value="name">{{ name }}</option>
              </select>
            </label>
            <label v-if="keys.length > 1">使用额度
              <select v-model="keyID" :disabled="busy">
                <option v-for="k in keys" :key="k.id" :value="k.id">{{ k.name }} · #{{ k.id }}</option>
              </select>
            </label>
            <p v-else-if="keys.length === 1" class="muted">使用「{{ keys[0].name }}」的额度和访问限制。</p>
            <label v-else class="confirm">
              <input v-model="create" type="checkbox" :disabled="busy" />
              <span>此分组还没有可用密钥。同意在流星 API 创建一枚有效期 90 天的「流星日程」密钥。</span>
            </label>
          </template>
          <p v-else-if="groups.length && !error" role="status">此分组暂无可用的文本模型，请切换分组。</p>
        </div>
        <p v-if="preview" class="muted">本机演示仅使用示例分组与模拟回复，不会调用真实模型或创建真实密钥。</p>
        <p v-else class="muted">提交录入时，日程会发送文字、日期、分类和提醒偏好。助手与简报首次使用前另行确认。费用由你的流星 API 账户承担，日程无法读取密钥或管理账户。</p>
        <p class="muted">授权有效期 90 天，可随时在日程中解除。<template v-if="!preview">仅在你主动发起连接时允许返回 <strong>{{ origin }}</strong>。</template></p>
        <div v-if="error" class="error" role="alert">
          {{ error }} <button type="button" :disabled="busy" @click="load">重试</button>
        </div>
        <footer>
          <button type="button" :disabled="busy" @click="decide(false)">取消</button>
          <button type="submit" class="primary" :disabled="!ready || busy">
            {{ busy ? '正在返回…' : '授权并返回日程' }}
          </button>
        </footer>
      </form>
    </section>
  </main>
</template>

<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { useRoute } from 'vue-router'
import { apiClient } from '@/api/client'
import { useAuthStore } from '@/stores/auth'

type Choice = { id: number; name: string }
const route = useRoute()
const auth = useAuthStore()
const groups = ref<Choice[]>([])
const keys = ref<Choice[]>([])
const models = ref<string[]>([])
const groupID = ref(0)
const keyID = ref(0)
const model = ref('')
const create = ref(false)
const origin = ref('')
const preview = computed(() => location.hostname === '127.0.0.1' && origin.value.startsWith('127.0.0.1:'))
const error = ref('')
const loading = ref(true)
const reading = ref(false)
const valid = ref(false)
const busy = ref(false)
const ready = computed(() => valid.value && !reading.value && !!groupID.value && models.value.includes(model.value) &&
  (keys.value.length ? keys.value.some(k => k.id === keyID.value) : create.value))
let generation = 0
let request: Record<string, string> = {}

function readRequest() {
  const params: Record<string, string> = {}
  const fields = ['client_id', 'redirect_uri', 'response_type', 'scope', 'state', 'code_challenge', 'code_challenge_method']
  if (Object.keys(route.query).length !== fields.length) throw Error()
  for (const key of fields) {
    const value = route.query[key]
    if (!value || typeof value !== 'string' || value.length > 1024) throw Error()
    params[key] = value
  }
  const proof = /^[\w-]{43}$/
  const url = new URL(params.redirect_uri)
  if (params.client_id !== 'meteor-todo' || params.response_type !== 'code' ||
      params.scope !== 'todo.chat' || params.code_challenge_method !== 'S256' ||
      !proof.test(params.state) || !proof.test(params.code_challenge) ||
      (url.protocol !== 'https:' && !(url.protocol === 'http:' && url.hostname === '127.0.0.1' && url.port)) ||
      url.origin + '/api/meteor/connection/callback' !== params.redirect_uri) throw Error()
  return params
}

async function load() {
  const id = ++generation
  loading.value = true
  busy.value = valid.value = false
  error.value = ''
  groups.value = []
  groupID.value = 0
  try {
    request = readRequest()
    const { data } = await apiClient.post<{ groups: Choice[] }>('/user/todo/options', request)
    if (id !== generation) return
    origin.value = new URL(request.redirect_uri).host
    groups.value = data.groups
    groupID.value = groups.value[0]?.id ?? 0
    valid.value = true
  } catch {
    if (id === generation) valid.value = false
  } finally {
    if (id === generation) loading.value = false
  }
  if (id === generation && valid.value) await loadModels()
}

async function loadModels() {
  const id = ++generation
  model.value = error.value = ''
  keys.value = []
  models.value = []
  create.value = false
  keyID.value = 0
  reading.value = !!groupID.value
  if (!groupID.value) return
  try {
    const { data } = await apiClient.post<{ models: string[]; keys: Choice[] }>('/user/todo/options', { ...request, group_id: groupID.value })
    if (id !== generation) return
    models.value = data.models
    keys.value = data.keys
    keyID.value = keys.value.find(k => k.name === '流星日程')?.id ?? keys.value[0]?.id ?? 0
    model.value = models.value.find(m => m === 'deepseek-v4.1-flash') ?? models.value[0] ?? ''
  } catch {
    if (id === generation) error.value = '未能载入分组模型。'
  } finally {
    if (id === generation) reading.value = false
  }
}

async function decide(approved: boolean) {
  if (!valid.value || busy.value || (approved && !ready.value)) return
  const id = ++generation
  busy.value = true
  error.value = ''
  try {
    const { data } = await apiClient.post<{ redirect_uri: string }>('/user/todo/decision', {
      ...request, approved,
      ...(approved ? { group_id: groupID.value, model: model.value, key_id: keyID.value, create_key: create.value } : {})
    })
    if (id !== generation) return
    const target = new URL(data.redirect_uri)
    if (target.origin + target.pathname !== request.redirect_uri || target.username || target.password || target.hash ||
        target.searchParams.size !== 2 || target.searchParams.get('state') !== request.state ||
        (approved ? !/^[\w-]{43}$/.test(target.searchParams.get('code') ?? '') : target.searchParams.get('error') !== 'access_denied')) throw Error()
    window.location.assign(target.href)
  } catch {
    if (id !== generation) return
    busy.value = reading.value = false
    error.value = '授权未完成，请重新确认分组和模型。'
  }
}
watch(() => [route.fullPath, auth.user?.id], load, { immediate: true })
</script>

<style scoped>
.todo-auth{--bg:#f3f6fb;--sheet:white;--ink:#17202f;--soft:#56647a;--field:#f2f5fa;--line:#dfe5ef;--link:#1266d7;display:grid;place-items:center;min-height:100dvh;background:radial-gradient(ellipse at 45% 0%,#82aff326,transparent 60%),var(--bg);color:var(--ink);padding:24px 16px;line-height:1.55}
.dark .todo-auth{color-scheme:dark;--bg:#10141b;--sheet:#1a202c;--ink:#f5f8fc;--soft:#b0bbce;--field:#232c3b;--line:#354154;--link:#8ebcff}
section{width:min(100%,460px);min-width:0;padding:clamp(22px,5vw,34px);border-radius:26px;background:var(--sheet);box-shadow:0 14px 55px #26365510;border:1px solid var(--line);overflow-wrap:anywhere}
header{display:grid;justify-items:center;gap:4px;text-align:center}
.symbol{display:grid;place-items:center;width:54px;height:54px;border-radius:16px;color:white;background:linear-gradient(140deg,#62ccfe,#2968f4 52%,#a18aff);box-shadow:0 6px 17px #267af02e}
header span{font-size:13px;color:var(--link);font-weight:600;margin-top:8px}
h1{font-size:24px;line-height:1.3;font-weight:660}
header p,.muted{color:var(--soft);font-size:13px}
form{display:grid;gap:14px;margin-top:24px}
.fields{display:grid;gap:16px}
label{display:grid;gap:7px;font-size:14px;font-weight:550;min-width:0}
select{width:100%;min-width:0;color:var(--ink);border:1px solid var(--line);background:var(--field);border-radius:12px;height:45px;padding:0 10px;font-size:16px}
.confirm{grid-template-columns:18px minmax(0,1fr);align-items:start;color:var(--soft);font-size:13px}
.confirm input{margin-top:4px}
button{color:var(--link);font-size:15px;font-weight:550;cursor:pointer}
footer{display:grid;grid-template-columns:1fr 2fr;gap:12px;margin-top:6px}
footer button{background:var(--field);border-radius:13px;min-height:46px}
.primary{background:#1168df;color:white}
button:disabled{opacity:.48;cursor:default}
.note{margin-top:24px;text-align:center;font-size:14px}
.error{color:#cf433b;font-size:14px}
@media(max-width:480px){.todo-auth{padding:14px}.fields{gap:12px}section{padding:23px 20px}form{margin-top:20px}}
</style>
