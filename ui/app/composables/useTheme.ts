import {
  DEFAULT_THEME_ID,
  THEME_STORAGE_KEY,
  isDarkTheme,
  isThemeID,
  resolveDefaultTheme,
  themes,
  type ThemeID,
} from '~/types/theme'

export function useTheme() {
  const activeTheme = useState<ThemeID>('lma-active-theme', () => DEFAULT_THEME_ID)
  const colorMode = useColorMode()

  const currentThemeMeta = computed(
    () => themes.find(t => t.id === activeTheme.value) ?? themes[0],
  )

  function applyTheme(next: ThemeID) {
    activeTheme.value = next
    const dark = isDarkTheme(next)
    colorMode.preference = dark ? 'dark' : 'light'

    if (import.meta.client) {
      document.documentElement.dataset.lmaTheme = next
      document.documentElement.classList.toggle('dark', dark)
      document.documentElement.classList.toggle('light', !dark)
    }
  }

  function setTheme(next: ThemeID) {
    if (!isThemeID(next)) return
    if (import.meta.client) {
      try {
        localStorage.setItem(THEME_STORAGE_KEY, next)
      } catch {
        // Ignore storage write failures.
      }
    }
    applyTheme(next)
  }

  function resetToSystemDefault() {
    if (import.meta.client) {
      try {
        localStorage.removeItem(THEME_STORAGE_KEY)
      } catch {
        // Ignore storage errors.
      }
      const prefersDark = typeof window.matchMedia === 'function'
        && window.matchMedia('(prefers-color-scheme: dark)').matches
      applyTheme(resolveDefaultTheme(prefersDark))
      return
    }
    applyTheme(DEFAULT_THEME_ID)
  }

  return {
    themes,
    activeTheme,
    currentThemeMeta,
    setTheme,
    resetToSystemDefault,
  }
}
