import { describe, expect, it } from 'vitest'
import {
  CC_SWITCH_USAGE_SCRIPT,
  CLAUDE_CC_SWITCH_MODEL,
  GEMINI_CC_SWITCH_MODEL,
  GROK_CC_SWITCH_MODEL,
  OPENAI_CC_SWITCH_CODEX_MODEL,
  buildCcSwitchImportDeeplink,
  formatCcSwitchProviderName,
  normalizeCcSwitchIconUrl,
  resolveCcSwitchClientOptions,
  type CcSwitchClientType
} from '@/utils/ccswitchImport'
import type { GroupPlatform } from '@/types'

function paramsFromDeeplink(deeplink: string): URLSearchParams {
  const query = deeplink.split('?')[1] || ''
  return new URLSearchParams(query)
}

function decodeUtf8Base64(b64: string): string {
  const bytes = Uint8Array.from(atob(b64), (char) => char.charCodeAt(0))
  return new TextDecoder().decode(bytes)
}

describe('ccswitchImport utils', () => {
  it('exposes expected default models', () => {
    expect(OPENAI_CC_SWITCH_CODEX_MODEL).toBe('gpt-6.1-sol')
    expect(GROK_CC_SWITCH_MODEL).toBe('grok-4.5')
    expect(CLAUDE_CC_SWITCH_MODEL).toBe('claude-sonnet-4-6')
    expect(GEMINI_CC_SWITCH_MODEL).toBe('gemini-2.5-pro')
  })

  it('formats default provider names as <siteName>_<keyName>', () => {
    expect(formatCcSwitchProviderName('流星API', 'plus')).toBe('流星API_plus')
    expect(formatCcSwitchProviderName(' 流星API ', ' my-key ')).toBe('流星API_my-key')
    expect(formatCcSwitchProviderName('流星API', '')).toBe('流星API')
    expect(formatCcSwitchProviderName('流星API', '   ')).toBe('流星API')
    expect(formatCcSwitchProviderName('', 'plus')).toBe('sub2api_plus')
    expect(formatCcSwitchProviderName(undefined, undefined)).toBe('sub2api')
  })

  it('validates iconUrl strictly per CC Switch icon_fetch rules', () => {
    expect(normalizeCcSwitchIconUrl('https://img.meteor21c.fun/logo-icon.png')).toBe(
      'https://img.meteor21c.fun/logo-icon.png'
    )
    expect(normalizeCcSwitchIconUrl('http://img.meteor21c.fun/logo-icon.png')).toBeUndefined()
    expect(normalizeCcSwitchIconUrl('/logo-icon.png')).toBeUndefined()
    expect(normalizeCcSwitchIconUrl('data:image/png;base64,abc')).toBeUndefined()
    expect(normalizeCcSwitchIconUrl('https://127.0.0.1/logo.png')).toBeUndefined()
    expect(normalizeCcSwitchIconUrl('https://localhost/logo.png')).toBeUndefined()
    expect(normalizeCcSwitchIconUrl('https://[::1]/logo.png')).toBeUndefined()
    expect(normalizeCcSwitchIconUrl('https://img.meteor21c.fun:8443/logo.png')).toBeUndefined()
    expect(normalizeCcSwitchIconUrl('https://user:pass@img.meteor21c.fun/logo.png')).toBeUndefined()
    expect(normalizeCcSwitchIconUrl('')).toBeUndefined()
  })

  it('resolves all supported client options with platform-aware availability', () => {
    const anthropicOptions = resolveCcSwitchClientOptions('anthropic')
    expect(anthropicOptions).toHaveLength(12)
    expect(anthropicOptions.find((item) => item.clientType === 'gemini')).toMatchObject({
      disabled: true,
      disabledReasonKey: 'geminiCliDisabledDesc'
    })
    expect(anthropicOptions.find((item) => item.clientType === 'claude')?.recommended).toBe(true)

    for (const geminiPlatform of ['gemini', 'antigravity', 'composite'] as GroupPlatform[]) {
      const options = resolveCcSwitchClientOptions(geminiPlatform)
      expect(options.find((item) => item.clientType === 'gemini')?.disabled).toBe(false)
    }

    const grokOptions = resolveCcSwitchClientOptions('grok')
    expect(grokOptions).toHaveLength(13)
    expect(grokOptions[0]).toMatchObject({
      clientType: 'grokbuild',
      recommended: true,
      disabled: false
    })
  })

  const baseInput = {
    baseUrl: 'https://api.example.com',
    providerName: '流星API_plus',
    apiKey: 'sk-test',
    usageScript: 'return true'
  }

  it.each([
    ['https://api.example.com', 'https://api.example.com'],
    ['https://api.example.com/', 'https://api.example.com'],
    ['https://api.example.com/v1', 'https://api.example.com/v1'],
    ['https://api.example.com/v1/', 'https://api.example.com/v1']
  ])('keeps Codex imports on the configured endpoint for base URL %s', (baseUrl, endpoint) => {
    const params = paramsFromDeeplink(
      buildCcSwitchImportDeeplink({
        ...baseInput,
        baseUrl,
        platform: 'openai',
        clientType: 'codex-http',
        iconUrl: 'https://img.meteor21c.fun/logo-icon.png'
      })
    )

    expect(params.get('resource')).toBe('provider')
    expect(params.get('app')).toBe('codex')
    expect(params.get('name')).toBe('流星API_plus')
    expect(params.get('apiFormat')).toBe('openai_responses')
    expect(params.get('endpoint')).toBe(endpoint)
    expect(params.get('model')).toBe(OPENAI_CC_SWITCH_CODEX_MODEL)
    expect(params.get('iconUrl')).toBe('https://img.meteor21c.fun/logo-icon.png')
    expect(decodeUtf8Base64(params.get('usageScript') || '')).toBe(baseInput.usageScript)
    const payload = JSON.parse(decodeUtf8Base64(params.get('config') || '')) as { config: string }
    expect(params.get('configFormat')).toBe('json')
    expect(payload.config).toContain(`base_url = "${endpoint}"`)
    expect(payload.config).toContain(`model = "${OPENAI_CC_SWITCH_CODEX_MODEL}"`)
    expect(payload.config.split('[model_providers.')[0]).toContain('web_search = "live"')
    expect(payload.config).toContain('requires_openai_auth = false')
    expect(payload.config).toContain('supports_websockets = false')
    expect(payload.config).toContain('experimental_bearer_token = "sk-test"')
    expect(payload.config).toContain('"x-openai-actor-authorization" = "local-image-extension"')
    expect(payload.config).not.toContain('[features]')
  })

  it('encodes embedded Codex configuration as UTF-8 and escapes TOML strings', () => {
    const apiKey = 'sk-"test\\key'
    const params = paramsFromDeeplink(
      buildCcSwitchImportDeeplink({
        ...baseInput,
        apiKey,
        baseUrl: 'https://example.com/网关',
        platform: 'openai',
        clientType: 'codex-websocket'
      })
    )
    const payload = JSON.parse(decodeUtf8Base64(params.get('config') || '')) as { config: string }
    expect(payload.config).toContain('base_url = "https://example.com/网关"')
    expect(payload.config).toContain('supports_websockets = true')
    expect(payload.config).toContain(`experimental_bearer_token = ${JSON.stringify(apiKey)}`)
    expect(params.get('apiKey')).toBe(apiKey)
  })

  it.each([
    'https://api.example.com',
    'https://api.example.com/',
    'https://api.example.com/v1',
    'https://api.example.com/v1/'
  ])('imports Grok Build with one /v1 suffix for base URL %s', (baseUrl) => {
    const params = paramsFromDeeplink(
      buildCcSwitchImportDeeplink({
        ...baseInput,
        baseUrl,
        platform: 'grok',
        clientType: 'grokbuild'
      })
    )

    expect(params.get('app')).toBe('grokbuild')
    expect(params.get('apiFormat')).toBe('openai_responses')
    expect(params.get('endpoint')).toBe('https://api.example.com/v1')
    expect(params.get('model')).toBe(GROK_CC_SWITCH_MODEL)
    expect(params.has('config')).toBe(false)
    expect(params.has('configFormat')).toBe(false)
  })

  it.each([
    { platform: 'anthropic' as GroupPlatform, clientType: 'claude' as const, app: 'claude', apiFormat: 'anthropic' },
    { platform: 'anthropic' as GroupPlatform, clientType: 'claude-desktop' as const, app: 'claude-desktop', apiFormat: 'anthropic' },
    { platform: 'gemini' as GroupPlatform, clientType: 'gemini' as const, app: 'gemini', apiFormat: 'gemini_native' }
  ])('omits default model for native $platform -> $clientType imports unless customized', ({ platform, clientType, app, apiFormat }) => {
    const params = paramsFromDeeplink(
      buildCcSwitchImportDeeplink({
        ...baseInput,
        platform,
        clientType
      })
    )

    expect(params.get('app')).toBe(app)
    expect(params.get('apiFormat')).toBe(apiFormat)
    expect(params.get('endpoint')).toBe(baseInput.baseUrl)
    expect(params.has('model')).toBe(false)
    expect(params.has('config')).toBe(false)

    const customParams = paramsFromDeeplink(
      buildCcSwitchImportDeeplink({
        ...baseInput,
        platform,
        clientType,
        model: 'custom-model-id'
      })
    )
    expect(customParams.get('model')).toBe('custom-model-id')
  })

  it('builds valid deep links for Hermes, DSH, Antigravity, WorkBuddy, ZCode, OpenCode, and OpenClaw', () => {
    const cases: Array<{
      platform: GroupPlatform
      clientType: CcSwitchClientType
      expectedApp: string
      expectedFormat: string
      expectedEndpoint: string
      expectedModel: string
    }> = [
      {
        platform: 'anthropic',
        clientType: 'hermes',
        expectedApp: 'hermes',
        expectedFormat: 'anthropic',
        expectedEndpoint: 'https://api.example.com',
        expectedModel: CLAUDE_CC_SWITCH_MODEL
      },
      {
        platform: 'openai',
        clientType: 'hermes',
        expectedApp: 'hermes',
        expectedFormat: 'openai_responses',
        expectedEndpoint: 'https://api.example.com/v1',
        expectedModel: OPENAI_CC_SWITCH_CODEX_MODEL
      },
      {
        platform: 'deepseek',
        clientType: 'dsh',
        expectedApp: 'dsh',
        expectedFormat: 'openai_chat',
        expectedEndpoint: 'https://api.example.com/v1',
        expectedModel: 'deepseek-v4-pro'
      },
      {
        platform: 'gemini',
        clientType: 'agy',
        expectedApp: 'agy',
        expectedFormat: 'gemini_native',
        expectedEndpoint: 'https://api.example.com',
        expectedModel: GEMINI_CC_SWITCH_MODEL
      },
      {
        platform: 'antigravity',
        clientType: 'agy',
        expectedApp: 'agy',
        expectedFormat: 'gemini_native',
        expectedEndpoint: 'https://api.example.com/antigravity',
        expectedModel: GEMINI_CC_SWITCH_MODEL
      },
      {
        platform: 'anthropic',
        clientType: 'agy',
        expectedApp: 'agy',
        expectedFormat: 'openai_chat',
        expectedEndpoint: 'https://api.example.com/v1',
        expectedModel: CLAUDE_CC_SWITCH_MODEL
      },
      {
        platform: 'anthropic',
        clientType: 'workbuddy',
        expectedApp: 'workbuddy',
        expectedFormat: 'openai_chat',
        expectedEndpoint: 'https://api.example.com/v1/chat/completions',
        expectedModel: CLAUDE_CC_SWITCH_MODEL
      },
      {
        platform: 'anthropic',
        clientType: 'zcode',
        expectedApp: 'zcode',
        expectedFormat: 'anthropic',
        expectedEndpoint: 'https://api.example.com',
        expectedModel: CLAUDE_CC_SWITCH_MODEL
      },
      {
        platform: 'anthropic',
        clientType: 'opencode',
        expectedApp: 'opencode',
        expectedFormat: 'anthropic',
        expectedEndpoint: 'https://api.example.com/v1',
        expectedModel: CLAUDE_CC_SWITCH_MODEL
      },
      {
        platform: 'antigravity',
        clientType: 'opencode',
        expectedApp: 'opencode',
        expectedFormat: 'anthropic',
        expectedEndpoint: 'https://api.example.com/antigravity/v1',
        expectedModel: CLAUDE_CC_SWITCH_MODEL
      },
      {
        platform: 'gemini',
        clientType: 'opencode',
        expectedApp: 'opencode',
        expectedFormat: 'gemini_native',
        expectedEndpoint: 'https://api.example.com/v1beta',
        expectedModel: GEMINI_CC_SWITCH_MODEL
      },
      {
        platform: 'anthropic',
        clientType: 'openclaw',
        expectedApp: 'openclaw',
        expectedFormat: 'anthropic',
        expectedEndpoint: 'https://api.example.com',
        expectedModel: CLAUDE_CC_SWITCH_MODEL
      },
      {
        platform: 'gemini',
        clientType: 'openclaw',
        expectedApp: 'openclaw',
        expectedFormat: 'gemini_native',
        expectedEndpoint: 'https://api.example.com/v1beta',
        expectedModel: GEMINI_CC_SWITCH_MODEL
      }
    ]

    for (const item of cases) {
      const params = paramsFromDeeplink(
        buildCcSwitchImportDeeplink({
          ...baseInput,
          platform: item.platform,
          clientType: item.clientType
        })
      )
      expect(params.get('app')).toBe(item.expectedApp)
      expect(params.get('apiFormat')).toBe(item.expectedFormat)
      expect(params.get('endpoint')).toBe(item.expectedEndpoint)
      expect(params.get('model')).toBe(item.expectedModel)
      expect(params.has('config')).toBe(false)
    }
  })

  it('imports composite keys as Claude Code, Codex HTTP, or Gemini CLI', () => {
    const claudeParams = paramsFromDeeplink(
      buildCcSwitchImportDeeplink({
        ...baseInput,
        platform: 'composite',
        clientType: 'claude'
      })
    )
    expect(claudeParams.get('app')).toBe('claude')
    expect(claudeParams.get('endpoint')).toBe(baseInput.baseUrl)
    expect(claudeParams.has('model')).toBe(false)

    const geminiParams = paramsFromDeeplink(
      buildCcSwitchImportDeeplink({
        ...baseInput,
        platform: 'composite',
        clientType: 'gemini'
      })
    )
    expect(geminiParams.get('app')).toBe('gemini')
    expect(geminiParams.get('endpoint')).toBe(baseInput.baseUrl)
    expect(geminiParams.has('config')).toBe(false)

    const codexParams = paramsFromDeeplink(
      buildCcSwitchImportDeeplink({
        ...baseInput,
        baseUrl: 'https://api.example.com/',
        platform: 'composite',
        clientType: 'codex-http'
      })
    )
    expect(codexParams.get('app')).toBe('codex')
    expect(codexParams.get('endpoint')).toBe('https://api.example.com')
    expect(codexParams.get('model')).toBe(OPENAI_CC_SWITCH_CODEX_MODEL)
    const payload = JSON.parse(decodeUtf8Base64(codexParams.get('config') || '')) as { config: string }
    expect(payload.config).toContain('supports_websockets = false')
  })
})

describe('CC Switch usage script', () => {
  // Mirrors CC Switch: substitute the template vars as text, evaluate, read request & extractor.
  function evalUsageScript(baseUrl: string) {
    const script = CC_SWITCH_USAGE_SCRIPT.split('{{baseUrl}}')
      .join(baseUrl)
      .split('{{apiKey}}')
      .join('sk-test')
    // eslint-disable-next-line no-new-func
    return new Function(`return ${script}`)() as {
      request: { url: string }
      extractor: (response: Record<string, unknown>) => Record<string, unknown>
    }
  }

  it.each([
    'https://api.example.com',
    'https://api.example.com/',
    'https://api.example.com/v1',
    'https://api.example.com/v1/',
    'https://api.example.com/v1beta',
    'https://api.example.com/v1/chat/completions',
    'https://api.example.com/antigravity',
    'https://api.example.com/antigravity/v1',
    'https://api.example.com/antigravity/v1beta'
  ])('queries exactly one /v1/usage for base URL %s', (baseUrl) => {
    expect(evalUsageScript(baseUrl).request.url).toBe('https://api.example.com/v1/usage')
  })

  it('works against the endpoint every platform and client import stores', () => {
    const platforms: GroupPlatform[] = ['anthropic', 'openai', 'grok', 'gemini', 'antigravity', 'composite']
    for (const platform of platforms) {
      for (const option of resolveCcSwitchClientOptions(platform)) {
        if (option.disabled) continue
        const endpoint = paramsFromDeeplink(
          buildCcSwitchImportDeeplink({
            baseUrl: 'https://api.example.com',
            platform,
            clientType: option.clientType,
            providerName: '流星API_test',
            apiKey: 'sk-test',
            usageScript: CC_SWITCH_USAGE_SCRIPT
          })
        ).get('endpoint') as string
        expect(evalUsageScript(endpoint).request.url).toBe('https://api.example.com/v1/usage')
      }
    }
  })

  it('extracts balance cleanly and hides negative unlimited remaining values', () => {
    const { extractor } = evalUsageScript('https://api.example.com')
    expect(
      extractor({
        isValid: true,
        planName: '钱包余额',
        remaining: 42.5,
        unit: 'USD',
        quota: { used: 7.5, limit: 50, unit: 'USD' }
      })
    ).toEqual({
      isValid: true,
      planName: '钱包余额',
      remaining: 42.5,
      used: 7.5,
      total: 50,
      unit: 'USD'
    })

    expect(
      extractor({
        isValid: true,
        planName: '包月订阅',
        remaining: -1,
        unit: 'USD'
      })
    ).toEqual({
      isValid: true,
      planName: '包月订阅',
      unit: 'USD'
    })
  })
})
