import { readFileSync } from 'node:fs'
import { dirname, resolve } from 'node:path'
import { fileURLToPath } from 'node:url'

import { describe, expect, it } from 'vitest'

const componentPath = resolve(dirname(fileURLToPath(import.meta.url)), '../MeteorAgentPromo.vue')
const componentSource = readFileSync(componentPath, 'utf8')

describe('MeteorAgentPromo destination', () => {
  it('points all promotion variants to the Planet Meteor agent page', () => {
    expect(componentSource).toContain("const meteorAgentUrl = 'https://meteor21c.fun/agent/'")
    expect(componentSource).not.toContain('dl.meteor21c.fun')
  })
})
