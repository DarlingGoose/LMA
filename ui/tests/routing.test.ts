import { describe, it } from 'node:test'
import assert from 'node:assert/strict'
import {
  resolvePostAuthDestination,
  sanitizeLastVisitedRoute,
  sanitizePostAuthRedirect,
} from '../app/utils/routing.ts'

describe('ONB-03/04/07 redirect sanitization & post-auth routing', () => {
  it('accepts valid same-origin app paths and preserves safe query strings', () => {
    assert.equal(sanitizePostAuthRedirect('/devices'), '/devices')
    assert.equal(sanitizePostAuthRedirect('/settings?tab=memory'), '/settings?tab=memory')
    assert.equal(sanitizePostAuthRedirect('/workspaces/join?code=abc123'), '/workspaces/join?code=abc123')
    assert.equal(sanitizePostAuthRedirect('/overview'), '/overview')
    assert.equal(sanitizePostAuthRedirect('/'), '/')
  })

  it('rejects protocol-relative, external schemes, encoded bypasses, backend APIs, and auth loops', () => {
    const bad = [
      '',
      '   ',
      'https://evil.example/phish',
      'http://evil.example',
      '//evil.example/path',
      '/\\evil.example',
      '/%2f/evil.example',
      '/%5cevil.example',
      'javascript:alert(1)',
      '/login',
      '/login?redirect=/devices',
      '/onboarding',
      '/onboarding?step=devices',
      '/about',
      '/v1/user/onboarding',
      '/user',
      '/user/login',
      '/devices\r\nSet-Cookie: a=1',
    ]
    for (const input of bad) {
      assert.equal(sanitizePostAuthRedirect(input), null, `expected ${JSON.stringify(input)} to be rejected`)
    }
  })

  it('strips sensitive query parameters and excludes unsafe routes from last visited memory', () => {
    assert.equal(sanitizeLastVisitedRoute('/settings?tab=reliability&token=secret'), '/settings?tab=reliability')
    assert.equal(sanitizeLastVisitedRoute('/workspaces/join?code=xyz'), null)
    assert.equal(sanitizeLastVisitedRoute('/login'), null)
    assert.equal(sanitizeLastVisitedRoute('/onboarding'), null)
    assert.equal(sanitizeLastVisitedRoute('/about'), null)
    assert.equal(sanitizeLastVisitedRoute('/doc/getting-started'), null)
    assert.equal(sanitizeLastVisitedRoute('/overview'), '/overview')
  })

  it('resolves post-auth destination with strict precedence', () => {
    // Explicit deep link always wins over onboarding and start page.
    assert.equal(
      resolvePostAuthDestination({
        explicitRedirect: '/workspaces/join?code=team1',
        onboardingEligible: true,
        startPage: 'overview',
      }),
      '/workspaces/join?code=team1',
    )

    // Eligible new account goes to /onboarding on ordinary entry.
    assert.equal(
      resolvePostAuthDestination({
        explicitRedirect: '/',
        onboardingEligible: true,
        startPage: 'chat',
      }),
      '/onboarding',
    )

    // Returning user with overview preference.
    assert.equal(
      resolvePostAuthDestination({
        onboardingEligible: false,
        startPage: 'overview',
      }),
      '/overview',
    )

    // Returning user with last_visited preference.
    assert.equal(
      resolvePostAuthDestination({
        onboardingEligible: false,
        startPage: 'last_visited',
        lastVisitedPath: '/devices',
      }),
      '/devices',
    )

    // An explicit Chat preference still opens Chat.
    assert.equal(
      resolvePostAuthDestination({
        onboardingEligible: false,
        startPage: 'chat',
      }),
      '/',
    )
    assert.equal(resolvePostAuthDestination({ onboardingEligible: false }), '/overview')
  })
})
