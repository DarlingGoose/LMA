import type { UserStartPage } from '~/types/api'

const DISALLOWED_REDIRECT_PREFIXES = [
  '/login',
  '/v1/',
  '/user/',
  '/onboarding',
]

const DISALLOWED_REDIRECT_EXACT = new Set([
  '/login',
  '/user',
  '/onboarding',
  '/about',
])

const SAFE_LAST_VISITED_PREFIXES = [
  '/overview',
  '/stats',
  '/devices',
  '/files',
  '/workspaces',
  '/mcp',
  '/plugins',
  '/opencode',
  '/settings',
]

const SENSITIVE_QUERY_KEYS = new Set([
  'invite',
  'code',
  'token',
  'challenge_token',
  'redirect',
  'password',
  'secret',
  'state',
])

/**
 * Validates that a post-auth redirect target is a safe same-origin application path.
 * Rejects protocol-relative URLs, external schemes, encoded slash/backslash bypasses,
 * backend API endpoints, and auth/onboarding loops.
 */
export function sanitizePostAuthRedirect(raw: unknown): string | null {
  if (typeof raw !== 'string') return null
  const trimmed = raw.trim()
  if (!trimmed || trimmed.length > 2048) return null

  // Reject control characters or whitespace inside the URL.
  if (/[\u0000-\u001f\u007f\r\n]/.test(trimmed)) return null

  // Must start with a single forward slash, never "//" or "/\"
  if (!trimmed.startsWith('/') || trimmed.startsWith('//') || trimmed.startsWith('/\\')) {
    return null
  }

  // Reject encoded slash/backslash tricks in the path portion before parsing.
  const pathBeforeQuery = trimmed.split(/[?#]/, 1)[0] || ''
  if (/%2f|%5c|\\/i.test(pathBeforeQuery)) {
    return null
  }

  let parsed: URL
  try {
    parsed = new URL(trimmed, 'https://lma.local')
  } catch {
    return null
  }

  // Must remain on the synthetic origin (catches scheme/host smuggling).
  if (parsed.origin !== 'https://lma.local') {
    return null
  }

  const pathname = parsed.pathname
  if (!pathname.startsWith('/') || pathname.startsWith('//')) {
    return null
  }

  if (DISALLOWED_REDIRECT_EXACT.has(pathname)) {
    return null
  }
  for (const prefix of DISALLOWED_REDIRECT_PREFIXES) {
    if (pathname.startsWith(prefix)) {
      return null
    }
  }

  return `${pathname}${parsed.search}${parsed.hash}`
}

/**
 * Strips sensitive query parameters and verifies a route is safe to remember as
 * the user's "last visited application page".
 */
export function sanitizeLastVisitedRoute(rawFullPath: string): string | null {
  const safe = sanitizePostAuthRedirect(rawFullPath)
  if (!safe) return null

  let parsed: URL
  try {
    parsed = new URL(safe, 'https://lma.local')
  } catch {
    return null
  }

  const pathname = parsed.pathname
  // Exclude invite acceptance, docs, public, and auth routes.
  if (pathname === '/workspaces/join' || pathname.startsWith('/doc') || pathname === '/about') {
    return null
  }

  const allowed =
    pathname === '/'
    || SAFE_LAST_VISITED_PREFIXES.some(p => pathname === p || pathname.startsWith(`${p}/`))

  if (!allowed) return null

  const cleanParams = new URLSearchParams()
  for (const [k, v] of parsed.searchParams.entries()) {
    if (!SENSITIVE_QUERY_KEYS.has(k.toLowerCase())) {
      cleanParams.set(k, v)
    }
  }
  const qs = cleanParams.toString()
  return qs ? `${pathname}?${qs}` : pathname
}

export interface PostAuthDestinationInput {
  explicitRedirect?: unknown
  onboardingEligible?: boolean
  startPage?: UserStartPage
  lastVisitedPath?: string | null
}

/**
 * Resolves the post-authentication destination with strict precedence:
 * 1. Validated explicit deep link / invitation route always wins.
 * 2. Eligible new / in-progress accounts are offered guided setup (/onboarding).
 * 3. Returning users respect their start page preference (default: Overview).
 */
export function resolvePostAuthDestination(input: PostAuthDestinationInput): string {
  const safeExplicit = sanitizePostAuthRedirect(input.explicitRedirect)
  if (safeExplicit && safeExplicit !== '/') {
    return safeExplicit
  }

  if (input.onboardingEligible) {
    return '/onboarding'
  }

  if (input.startPage === 'overview') {
    return '/overview'
  }

  if (input.startPage === 'last_visited' && input.lastVisitedPath) {
    const safeLast = sanitizeLastVisitedRoute(input.lastVisitedPath)
    if (safeLast) return safeLast
  }

  return input.startPage === 'chat' ? '/' : '/overview'
}
