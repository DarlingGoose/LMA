const TZ_STORAGE_KEY = 'lma-user-timezone'

export const COMMON_TIMEZONES = [
  'Asia/Tokyo',
  'Asia/Seoul',
  'Asia/Shanghai',
  'Asia/Singapore',
  'Asia/Kolkata',
  'Australia/Sydney',
  'Europe/London',
  'Europe/Berlin',
  'Europe/Paris',
  'America/New_York',
  'America/Chicago',
  'America/Denver',
  'America/Los_Angeles',
  'Pacific/Honolulu',
  'UTC',
] as const

export function useUserTimezone() {
  // Empty string means "Auto (use browser timezone)".
  const manualTimezone = useState<string>('lma-manual-timezone', () => '')
  const initialized = useState<boolean>('lma-manual-timezone-init', () => false)

  const browserTimezone = computed<string>(() => {
    if (import.meta.client) {
      try {
        return Intl.DateTimeFormat().resolvedOptions().timeZone || 'UTC'
      } catch {
        return 'UTC'
      }
    }
    return 'UTC'
  })

  if (import.meta.client && !initialized.value) {
    initialized.value = true
    try {
      manualTimezone.value = localStorage.getItem(TZ_STORAGE_KEY) || ''
    } catch {
      manualTimezone.value = ''
    }
  }

  const effectiveTimezone = computed<string>(() =>
    manualTimezone.value.trim() || browserTimezone.value,
  )

  function setTimezone(tz: string) {
    manualTimezone.value = tz.trim()
    if (import.meta.client) {
      try {
        if (manualTimezone.value) {
          localStorage.setItem(TZ_STORAGE_KEY, manualTimezone.value)
        } else {
          localStorage.removeItem(TZ_STORAGE_KEY)
        }
      } catch {
        // Ignore storage failures.
      }
    }
  }

  const timezoneOptions = computed<string[]>(() => {
    const set = new Set<string>(COMMON_TIMEZONES)
    if (browserTimezone.value) set.add(browserTimezone.value)
    if (manualTimezone.value) set.add(manualTimezone.value)
    return Array.from(set).sort()
  })

  return {
    manualTimezone,
    browserTimezone,
    effectiveTimezone,
    timezoneOptions,
    setTimezone,
  }
}
