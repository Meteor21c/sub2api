import type { GroupPlatform } from '@/types'
import { buildCodexApiKeyAuthConfig } from '@/utils/codexAuthConfig'

export const OPENAI_CC_SWITCH_CODEX_MODEL = 'gpt-6.1-sol'
export const GROK_CC_SWITCH_MODEL = 'grok-4.5'
export const CLAUDE_CC_SWITCH_MODEL = 'claude-sonnet-4-6'
export const GEMINI_CC_SWITCH_MODEL = 'gemini-2.5-pro'

export type CcSwitchApiFormat =
  | 'anthropic'
  | 'openai_chat'
  | 'openai_responses'
  | 'gemini_native'

export type CcSwitchClientType =
  | 'codex-http'
  | 'codex-websocket'
  | 'claude'
  | 'claude-desktop'
  | 'gemini'
  | 'hermes'
  | 'dsh'
  | 'agy'
  | 'workbuddy'
  | 'zcode'
  | 'opencode'
  | 'openclaw'
  | 'grokbuild'

export interface CcSwitchClientOption {
  clientType: CcSwitchClientType
  app: string
  labelKey: string
  descKey: string
  disabled: boolean
  disabledReasonKey?: string
  requiresModel: boolean
  apiFormat: CcSwitchApiFormat
  apiFormatBadge: string
  defaultModel: string
  recommended?: boolean
}

export interface CcSwitchImportConfig {
  app: string
  endpoint: string
  apiFormat: CcSwitchApiFormat
  model?: string
}

export interface CcSwitchImportDeeplinkInput {
  baseUrl: string
  platform?: GroupPlatform | null
  clientType: CcSwitchClientType
  providerName: string
  apiKey: string
  usageScript: string
  model?: string
  iconUrl?: string
}

const PLATFORM_DEFAULT_MODELS: Record<string, string> = {
  anthropic: CLAUDE_CC_SWITCH_MODEL,
  openai: OPENAI_CC_SWITCH_CODEX_MODEL,
  gemini: GEMINI_CC_SWITCH_MODEL,
  antigravity: CLAUDE_CC_SWITCH_MODEL,
  grok: GROK_CC_SWITCH_MODEL,
  kimi: 'kimi-k2.5',
  zhipu: 'glm-4.7',
  deepseek: 'deepseek-v4-pro',
  minimax: 'MiniMax-M3',
  opencode_go: 'glm-5.3',
  ollama_cloud: 'gpt-oss:120b',
  composite: CLAUDE_CC_SWITCH_MODEL
}

const API_FORMAT_BADGES: Record<CcSwitchApiFormat, string> = {
  anthropic: 'Anthropic',
  openai_responses: 'Responses',
  openai_chat: 'Chat Completions',
  gemini_native: 'Gemini'
}

/**
 * Balance query CC Switch runs against the imported provider. CC Switch fills
 * `{{baseUrl}}` with the provider's base URL as stored — clients may carry
 * `/v1`, `/v1beta`, `/v1/chat/completions`, or `/antigravity` suffixes — then
 * evaluates the script, so the URL strips known API path suffixes before
 * appending `/v1/usage`.
 */
export const CC_SWITCH_USAGE_SCRIPT = `({
    request: {
      url: "{{baseUrl}}".replace(/\\/+$/, "").replace(/\\/v1\\/chat\\/completions$/, "").replace(/\\/v1beta$/, "").replace(/\\/v1$/, "").replace(/\\/antigravity$/, "") + "/v1/usage",
      method: "GET",
      headers: { "Authorization": "Bearer {{apiKey}}" }
    },
    extractor: function(response) {
      var quota = response && response.quota ? response.quota : {};
      var rawRemaining = response && response.remaining !== undefined
        ? response.remaining
        : (quota.remaining !== undefined ? quota.remaining : response && response.balance);
      var unit = (response && response.unit) || quota.unit || "USD";
      var isValid = response && response.is_active !== undefined
        ? response.is_active
        : (response && response.isValid !== undefined ? response.isValid : true);
      var result = {
        isValid: isValid,
        unit: unit
      };
      if (response && typeof response.planName === "string") {
        result.planName = response.planName;
      }
      if (typeof rawRemaining === "number" && rawRemaining >= 0) {
        result.remaining = rawRemaining;
      }
      if (typeof quota.limit === "number" && quota.limit > 0) {
        result.used = quota.used;
        result.total = quota.limit;
      }
      if (!result.isValid) {
        result.invalidMessage = response && response.status ? String(response.status) : "Query failed";
      }
      return result;
    }
  })`

function withoutTrailingSlashes(baseUrl: string): string {
  return baseUrl.replace(/\/+$/, '')
}

function baseRoot(baseUrl: string): string {
  return withoutTrailingSlashes(baseUrl).replace(/\/v1$/, '')
}

function withV1Endpoint(baseUrl: string): string {
  const normalizedBaseUrl = withoutTrailingSlashes(baseUrl)
  return normalizedBaseUrl.endsWith('/v1') ? normalizedBaseUrl : `${normalizedBaseUrl}/v1`
}

function withV1BetaEndpoint(baseUrl: string): string {
  const root = baseRoot(baseUrl)
  return root.endsWith('/v1beta') ? root : `${root}/v1beta`
}

function encodeUtf8Base64(text: string): string {
  const bytes = new TextEncoder().encode(text)
  return btoa(Array.from(bytes, (byte) => String.fromCharCode(byte)).join(''))
}

function isIpHostname(hostname: string): boolean {
  if (!hostname) return true
  if (hostname.startsWith('[') && hostname.endsWith(']')) return true
  if (hostname.includes(':')) return true
  return /^\d{1,3}(\.\d{1,3}){3}$/.test(hostname)
}

/**
 * Formats the default provider display name as `<siteName>_<keyName>`,
 * falling back to `<siteName>` when the key name is blank.
 */
export function formatCcSwitchProviderName(
  siteName: string | undefined | null,
  keyName: string | undefined | null
): string {
  const site = (siteName || '').trim() || 'sub2api'
  const key = (keyName || '').trim()
  return key ? `${site}_${key}` : site
}

/**
 * Validates and normalizes `iconUrl` against CC Switch's `icon_fetch` rules:
 * HTTPS scheme, public domain hostname (not IP/localhost), default port, no userinfo.
 */
export function normalizeCcSwitchIconUrl(iconUrl: string | undefined | null): string | undefined {
  const trimmed = (iconUrl || '').trim()
  if (!trimmed) return undefined
  try {
    const parsed = new URL(trimmed)
    if (parsed.protocol !== 'https:') return undefined
    if (parsed.username || parsed.password || parsed.port) return undefined
    const host = parsed.hostname.toLowerCase()
    if (!host || host === 'localhost' || !host.includes('.') || isIpHostname(host)) {
      return undefined
    }
    return parsed.toString()
  } catch {
    return undefined
  }
}

export function isGeminiNativeSupportedPlatform(platform: GroupPlatform | undefined | null): boolean {
  return platform === 'gemini' || platform === 'antigravity' || platform === 'composite'
}

export function getDefaultCcSwitchModel(
  platform: GroupPlatform | undefined | null,
  clientType?: CcSwitchClientType
): string {
  const resolvedPlatform = platform || 'anthropic'
  if (clientType === 'codex-http' || clientType === 'codex-websocket') {
    if (resolvedPlatform === 'openai' || resolvedPlatform === 'composite') {
      return OPENAI_CC_SWITCH_CODEX_MODEL
    }
    return PLATFORM_DEFAULT_MODELS[resolvedPlatform] || OPENAI_CC_SWITCH_CODEX_MODEL
  }
  if (clientType === 'grokbuild') {
    return resolvedPlatform === 'grok'
      ? GROK_CC_SWITCH_MODEL
      : PLATFORM_DEFAULT_MODELS[resolvedPlatform] || GROK_CC_SWITCH_MODEL
  }
  if (clientType === 'gemini' || clientType === 'agy') {
    if (resolvedPlatform === 'gemini' || resolvedPlatform === 'antigravity') {
      return GEMINI_CC_SWITCH_MODEL
    }
  }
  if (clientType === 'claude' || clientType === 'claude-desktop') {
    if (resolvedPlatform === 'anthropic' || resolvedPlatform === 'antigravity' || resolvedPlatform === 'composite') {
      return CLAUDE_CC_SWITCH_MODEL
    }
  }
  return PLATFORM_DEFAULT_MODELS[resolvedPlatform] || CLAUDE_CC_SWITCH_MODEL
}

function resolveMultiFormat(
  platform: GroupPlatform | undefined | null,
  supportsGeminiNative: boolean
): CcSwitchApiFormat {
  const resolved = platform || 'anthropic'
  if (resolved === 'anthropic' || resolved === 'antigravity') {
    return 'anthropic'
  }
  if (resolved === 'openai' || resolved === 'grok') {
    return 'openai_responses'
  }
  if (resolved === 'gemini' && supportsGeminiNative) {
    return 'gemini_native'
  }
  return 'openai_chat'
}

export function resolveCcSwitchImportConfig(
  platform: GroupPlatform | undefined | null,
  clientType: CcSwitchClientType,
  baseUrl: string,
  customModel?: string
): CcSwitchImportConfig {
  const resolvedPlatform = platform || 'anthropic'
  const trimmedModel = (customModel || '').trim()
  const root = baseRoot(baseUrl)
  const isAntigravity = resolvedPlatform === 'antigravity'
  const isNativeClaude =
    resolvedPlatform === 'anthropic' ||
    resolvedPlatform === 'antigravity' ||
    resolvedPlatform === 'composite'
  const defaultModel = getDefaultCcSwitchModel(resolvedPlatform, clientType)

  switch (clientType) {
    case 'codex-http':
    case 'codex-websocket':
      return {
        app: 'codex',
        apiFormat: 'openai_responses',
        // Preserve base URL without adding a duplicate /v1; Sub2API serves /responses at root and /v1.
        endpoint: withoutTrailingSlashes(baseUrl),
        model: trimmedModel || defaultModel
      }
    case 'claude':
      return {
        app: 'claude',
        apiFormat: 'anthropic',
        endpoint: isAntigravity ? `${withoutTrailingSlashes(baseUrl)}/antigravity` : root,
        model: trimmedModel || (isNativeClaude ? undefined : defaultModel)
      }
    case 'claude-desktop':
      return {
        app: 'claude-desktop',
        apiFormat: 'anthropic',
        endpoint: isAntigravity ? `${withoutTrailingSlashes(baseUrl)}/antigravity` : root,
        model: trimmedModel || (isNativeClaude ? undefined : defaultModel)
      }
    case 'gemini':
      return {
        app: 'gemini',
        apiFormat: 'gemini_native',
        endpoint: isAntigravity ? `${withoutTrailingSlashes(baseUrl)}/antigravity` : root,
        model: trimmedModel || undefined
      }
    case 'hermes': {
      const apiFormat = resolveMultiFormat(resolvedPlatform, false)
      const endpoint =
        apiFormat === 'anthropic'
          ? isAntigravity
            ? `${root}/antigravity`
            : root
          : withV1Endpoint(baseUrl)
      return {
        app: 'hermes',
        apiFormat,
        endpoint,
        model: trimmedModel || defaultModel
      }
    }
    case 'dsh': {
      const apiFormat = resolveMultiFormat(resolvedPlatform, false)
      const endpoint =
        apiFormat === 'anthropic'
          ? isAntigravity
            ? `${root}/antigravity`
            : root
          : withV1Endpoint(baseUrl)
      return {
        app: 'dsh',
        apiFormat,
        endpoint,
        model: trimmedModel || defaultModel
      }
    }
    case 'agy': {
      const useGeminiNative = resolvedPlatform === 'gemini' || resolvedPlatform === 'antigravity'
      return {
        app: 'agy',
        apiFormat: useGeminiNative ? 'gemini_native' : 'openai_chat',
        endpoint: useGeminiNative
          ? isAntigravity
            ? `${root}/antigravity`
            : root
          : withV1Endpoint(baseUrl),
        model: trimmedModel || defaultModel
      }
    }
    case 'workbuddy':
      return {
        app: 'workbuddy',
        apiFormat: 'openai_chat',
        // WorkBuddy requires the full Chat Completions URL; CC Switch does not append a path.
        endpoint: `${root}/v1/chat/completions`,
        model: trimmedModel || defaultModel
      }
    case 'zcode': {
      const apiFormat = resolveMultiFormat(resolvedPlatform, false)
      const endpoint =
        apiFormat === 'anthropic'
          ? isAntigravity
            ? `${root}/antigravity`
            : root
          : withV1Endpoint(baseUrl)
      return {
        app: 'zcode',
        apiFormat,
        endpoint,
        model: trimmedModel || defaultModel
      }
    }
    case 'opencode': {
      const apiFormat = resolveMultiFormat(resolvedPlatform, true)
      const endpoint =
        apiFormat === 'gemini_native'
          ? withV1BetaEndpoint(baseUrl)
          : isAntigravity && apiFormat === 'anthropic'
            ? `${root}/antigravity/v1`
            : withV1Endpoint(baseUrl)
      return {
        app: 'opencode',
        apiFormat,
        endpoint,
        model: trimmedModel || defaultModel
      }
    }
    case 'openclaw': {
      const apiFormat = resolveMultiFormat(resolvedPlatform, true)
      const endpoint =
        apiFormat === 'gemini_native'
          ? withV1BetaEndpoint(baseUrl)
          : apiFormat === 'anthropic'
            ? isAntigravity
              ? `${root}/antigravity`
              : root
            : withV1Endpoint(baseUrl)
      return {
        app: 'openclaw',
        apiFormat,
        endpoint,
        model: trimmedModel || defaultModel
      }
    }
    case 'grokbuild':
      return {
        app: 'grokbuild',
        apiFormat: 'openai_responses',
        endpoint: withV1Endpoint(baseUrl),
        model: trimmedModel || defaultModel
      }
  }
}

export function resolveCcSwitchClientOptions(
  platform: GroupPlatform | undefined | null
): CcSwitchClientOption[] {
  const resolvedPlatform = platform || 'anthropic'
  const geminiEnabled = isGeminiNativeSupportedPlatform(resolvedPlatform)

  const makeOption = (
    clientType: CcSwitchClientType,
    labelKey: string,
    descKey: string,
    requiresModel: boolean,
    opts?: { disabled?: boolean; disabledReasonKey?: string; recommended?: boolean }
  ): CcSwitchClientOption => {
    const resolved = resolveCcSwitchImportConfig(resolvedPlatform, clientType, 'https://example.com')
    return {
      clientType,
      app: resolved.app,
      labelKey,
      descKey,
      disabled: opts?.disabled ?? false,
      disabledReasonKey: opts?.disabledReasonKey,
      requiresModel,
      apiFormat: resolved.apiFormat,
      apiFormatBadge: API_FORMAT_BADGES[resolved.apiFormat],
      defaultModel: getDefaultCcSwitchModel(resolvedPlatform, clientType),
      recommended: opts?.recommended
    }
  }

  const options: CcSwitchClientOption[] = [
    makeOption('codex-http', 'codexHttp', 'codexHttpDesc', false, {
      recommended: resolvedPlatform === 'openai'
    }),
    makeOption('codex-websocket', 'codexWebSocket', 'codexWebSocketDesc', false),
    makeOption('claude', 'claudeCode', 'claudeCodeDesc', false, {
      recommended:
        resolvedPlatform !== 'openai' &&
        resolvedPlatform !== 'gemini' &&
        resolvedPlatform !== 'grok'
    }),
    makeOption('claude-desktop', 'claudeDesktop', 'claudeDesktopDesc', false),
    makeOption('gemini', 'geminiCli', 'geminiCliDesc', false, {
      disabled: !geminiEnabled,
      disabledReasonKey: geminiEnabled ? undefined : 'geminiCliDisabledDesc',
      recommended: resolvedPlatform === 'gemini'
    }),
    makeOption('hermes', 'hermes', 'hermesDesc', true),
    makeOption('dsh', 'deepseekHarness', 'deepseekHarnessDesc', true),
    makeOption('agy', 'antigravity', 'antigravityDesc', true),
    makeOption('workbuddy', 'workbuddy', 'workbuddyDesc', true),
    makeOption('zcode', 'zcode', 'zcodeDesc', true),
    makeOption('opencode', 'openCode', 'openCodeDesc', true),
    makeOption('openclaw', 'openClaw', 'openClawDesc', true)
  ]

  if (resolvedPlatform === 'grok') {
    options.unshift(
      makeOption('grokbuild', 'grokBuild', 'grokBuildDesc', false, {
        recommended: true
      })
    )
  }

  return options
}

export function buildCcSwitchImportDeeplink(input: CcSwitchImportDeeplinkInput): string {
  const config = resolveCcSwitchImportConfig(
    input.platform,
    input.clientType,
    input.baseUrl,
    input.model
  )
  const entries: [string, string][] = [
    ['resource', 'provider'],
    ['app', config.app],
    ['name', input.providerName],
    ['homepage', input.baseUrl],
    ['endpoint', config.endpoint],
    ['apiKey', input.apiKey],
    ['apiFormat', config.apiFormat]
  ]

  if (config.model) {
    entries.splice(2, 0, ['model', config.model])
  }

  const iconUrl = normalizeCcSwitchIconUrl(input.iconUrl)
  if (iconUrl) {
    entries.push(['iconUrl', iconUrl])
  }

  entries.push(
    ['usageEnabled', 'true'],
    ['usageScript', encodeUtf8Base64(input.usageScript)],
    ['usageAutoInterval', '30']
  )

  if (config.app === 'codex') {
    // CC Switch's embedded-config import preserves provider auth and headers.
    // It deliberately leaves global [features] settings to the user.
    const transport =
      input.clientType === 'codex-http' || input.clientType === 'codex-websocket'
        ? `supports_websockets = ${input.clientType === 'codex-websocket'}\n`
        : ''
    const codexConfig = `model_provider = "sub2api"
model = ${JSON.stringify(config.model)}
web_search = "live"

[model_providers.sub2api]
name = "Sub2API"
base_url = ${JSON.stringify(config.endpoint)}
wire_api = "responses"
${transport}${buildCodexApiKeyAuthConfig(input.apiKey)}
`
    const payload = JSON.stringify({ config: codexConfig })
    entries.push(['configFormat', 'json'])
    entries.push(['config', encodeUtf8Base64(payload)])
  }

  return `ccswitch://v1/import?${new URLSearchParams(entries).toString()}`
}
