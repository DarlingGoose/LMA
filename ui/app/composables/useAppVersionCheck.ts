interface CLIVersionInfo {
  latest?: string
  min_supported?: string
  install_cmd?: string
  releases_url?: string
}

export interface VersionInfoResponse {
  server?: string
  commit?: string
  build_date?: string
  protocol_version?: number
  cli?: CLIVersionInfo
}

const POLL_INTERVAL_MS = 5 * 60 * 1000
const MIN_CHECK_GAP_MS = 60 * 1000

function buildFingerprint(info: VersionInfoResponse): string {
  const server = (info.server || '').trim()
  const commit = (info.commit || '').trim()
  const buildDate = (info.build_date || '').trim()
  if (!server && !commit && !buildDate) return ''
  return `${server}|${commit}|${buildDate}`
}

export function isSemverLike(raw?: string | null): boolean {
  const s = (raw || '').trim().replace(/^v/, '').split(/[-+]/)[0] || ''
  if (!s) return false
  const parts = s.split('.')
  if (parts.length < 2 || parts.length > 3) return false
  return parts.every(p => /^\d+$/.test(p))
}

export function compareSemver(a: string, b: string): number {
  const parse = (raw: string) => {
    const clean = raw.trim().replace(/^v/, '').split('+')[0] || ''
    const [core = '', pre = ''] = clean.split('-', 2)
    const nums = core.split('.').map(n => Number.parseInt(n, 10) || 0)
    return { nums: [nums[0] || 0, nums[1] || 0, nums[2] || 0], pre }
  }
  const pa = parse(a)
  const pb = parse(b)
  for (let i = 0; i < 3; i++) {
    if (pa.nums[i]! < pb.nums[i]!) return -1
    if (pa.nums[i]! > pb.nums[i]!) return 1
  }
  if (pa.pre === pb.pre) return 0
  if (!pa.pre) return 1
  if (!pb.pre) return -1
  return pa.pre.localeCompare(pb.pre)
}

export function useAppVersionCheck() {
  const api = useApi()
  const config = useRuntimeConfig()

  const updateAvailable = useState<boolean>('lma-version:update-available', () => false)
  const latestVersion = useState<string>('lma-version:latest', () => '')
  const latestCLIVersion = useState<string>('lma-version:cli-latest', () => '')
  const cliInstallCmd = useState<string>('lma-version:cli-install-cmd', () => 'go install github.com/DarlingGoose/lma@latest')
  const cliReleasesUrl = useState<string>('lma-version:cli-releases-url', () => 'https://github.com/DarlingGoose/lma/releases')
  const dismissedFingerprint = useState<string>('lma-version:dismissed', () => '')

  let initialFingerprint = ''
  let latestFingerprint = ''
  let lastCheckedAt = 0
  let intervalId: ReturnType<typeof setInterval> | null = null

  async function check(force = false) {
    if (!import.meta.client) return
    const now = Date.now()
    if (!force && lastCheckedAt > 0 && now - lastCheckedAt < MIN_CHECK_GAP_MS) {
      return
    }
    lastCheckedAt = now

    try {
      const res = await fetch(api.resolveUrl('/v1/info/version'), {
        method: 'GET',
        headers: { Accept: 'application/json' },
        cache: 'no-store',
      })
      if (!res.ok) return
      const data = (await res.json()) as VersionInfoResponse
      const fp = buildFingerprint(data)
      if (!fp) return

      const serverTag = (data.server || '').trim()
      const cliLatest = (data.cli?.latest || serverTag).trim()
      if (cliLatest) latestCLIVersion.value = cliLatest
      if (data.cli?.install_cmd) cliInstallCmd.value = data.cli.install_cmd
      if (data.cli?.releases_url) cliReleasesUrl.value = data.cli.releases_url

      if (!initialFingerprint) {
        initialFingerprint = fp
        // Also notice if the UI container's baked tag is behind the live API tag.
        const uiTag = String(config.public.appVersion || '').trim()
        if (isSemverLike(uiTag) && isSemverLike(serverTag) && compareSemver(uiTag, serverTag) < 0 && fp !== dismissedFingerprint.value) {
          latestFingerprint = fp
          latestVersion.value = serverTag
          updateAvailable.value = true
        }
        return
      }

      if (fp !== initialFingerprint && fp !== dismissedFingerprint.value) {
        latestFingerprint = fp
        latestVersion.value = serverTag
        updateAvailable.value = true
      }
    } catch {
      // Silently ignore offline / transient errors so the UI is never disrupted.
    }
  }

  function isOutdatedClientVersion(clientVer?: string | null): boolean {
    const cur = (clientVer || '').trim()
    const target = latestCLIVersion.value.trim()
    if (!isSemverLike(cur) || !isSemverLike(target)) return false
    return compareSemver(cur, target) < 0
  }

  function handleVisibilityChange() {
    if (document.visibilityState === 'visible') {
      void check(false)
    }
  }

  function start() {
    if (!import.meta.client || intervalId !== null) return
    void check(true)
    intervalId = setInterval(() => {
      if (document.visibilityState === 'visible') {
        void check(true)
      }
    }, POLL_INTERVAL_MS)
    document.addEventListener('visibilitychange', handleVisibilityChange)
  }

  function stop() {
    if (intervalId !== null) {
      clearInterval(intervalId)
      intervalId = null
    }
    if (import.meta.client) {
      document.removeEventListener('visibilitychange', handleVisibilityChange)
    }
  }

  function dismiss() {
    if (latestFingerprint) {
      dismissedFingerprint.value = latestFingerprint
    }
    updateAvailable.value = false
  }

  function refreshNow() {
    if (import.meta.client) {
      window.location.reload()
    }
  }

  return {
    updateAvailable,
    latestVersion,
    latestCLIVersion,
    cliInstallCmd,
    cliReleasesUrl,
    isOutdatedClientVersion,
    start,
    stop,
    check,
    dismiss,
    refreshNow,
  }
}
