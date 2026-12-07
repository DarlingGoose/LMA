import { describe, it } from 'node:test'
import assert from 'node:assert/strict'
import { readFileSync } from 'node:fs'
import { resolve } from 'node:path'

describe('ONB-08 release gates, contracts & link integrity', () => {
  it('resolves every internal /doc/<slug> link in features.ts to a shipped doc guide', () => {
    const docsSrc = readFileSync(resolve('app/data/docs.ts'), 'utf8')
    const featuresSrc = readFileSync(resolve('app/data/features.ts'), 'utf8')

    const validSlugs = new Set(
      Array.from(docsSrc.matchAll(/slug:\s*'([^']+)'/g), m => m[1]),
    )
    assert.ok(validSlugs.size >= 10, 'expected shipped doc slugs in docs.ts')

    const docLinks = Array.from(featuresSrc.matchAll(/docsUrl:\s*'\/doc\/([^']+)'/g), m => m[1])
    assert.ok(docLinks.length > 0, 'expected internal /doc/ links in features.ts')
    for (const slug of docLinks) {
      assert.ok(validSlugs.has(slug), `features.ts references unknown doc slug "${slug}"`)
    }
  })

  it('keeps frontend feature IDs and step IDs synchronized with Go backend allowlists', () => {
    const goSrc = readFileSync(resolve('../internal/apiserver/onboarding.go'), 'utf8')
    const featuresSrc = readFileSync(resolve('app/data/features.ts'), 'utf8')
    const featureIds = Array.from(featuresSrc.matchAll(/^\s{4}id:\s*'([^']+)'/gm), m => m[1])
      .filter(id => !['compute', 'context', 'capabilities', 'trust'].includes(id))

    assert.ok(featureIds.length >= 10, `expected >= 10 feature IDs, found ${featureIds.length}`)
    for (const id of featureIds) {
      assert.ok(goSrc.includes(`"${id}":`), `Go onboarding allowlist missing feature ID "${id}"`)
    }

    const expectedSteps = ['welcome', 'devices', 'workspaces', 'storage-memory', 'reliability', 'capabilities', 'finish']
    for (const step of expectedSteps) {
      assert.ok(goSrc.includes(`"${step}":`), `Go onboarding allowlist missing step ID "${step}"`)
    }
  })

  it('removes automatic onboarding modal triggers from default layout', () => {
    const defaultLayout = readFileSync(resolve('app/layouts/default.vue'), 'utf8')
    assert.equal(defaultLayout.includes('OnboardingChecklist'), false)
    assert.equal(defaultLayout.includes('lma-onboarding-dismissed'), false)
    assert.ok(defaultLayout.includes("to: '/onboarding'"), 'Account menu should link to /onboarding')
    assert.ok(defaultLayout.includes("to: '/overview'"), 'Primary nav should include /overview')
  })

  it('keeps public layout and /about free of private authenticated data calls', () => {
    const publicLayout = readFileSync(resolve('app/layouts/public.vue'), 'utf8')
    const aboutPage = readFileSync(resolve('app/pages/about.vue'), 'utf8')
    const forbidden = ['useConnectors', 'useWorkspaceContext', 'useOnboarding', 'useReliabilityPreferences', 'useOverview']
    for (const sym of forbidden) {
      assert.equal(publicLayout.includes(sym), false, `layouts/public.vue must not call ${sym}`)
      assert.equal(aboutPage.includes(sym), false, `pages/about.vue must not call ${sym}`)
    }
  })
})
