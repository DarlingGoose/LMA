import {
  DEFAULT_THEME_ID,
  THEME_STORAGE_KEY,
  isDarkTheme,
  isThemeID,
  themes,
  type ThemeID,
} from '~/types/theme'

export function useTheme() {
  const activeTheme = useState<ThemeID>('lma-active-theme', () => DEFAULT_THEME_ID)
  const colorMode = useColorMode()

  const currentThemeMeta = computed(
    () => themes.find(t => t.id === activeTheme.value) ?? themes[0],
  )

  function setTheme(next: ThemeID) {
    if (!isThemeID(next)) return
    activeTheme.value = next
    const dark = isDarkTheme(next)
    colorMode.preference = dark ? 'dark' : 'light'

    if (import.meta.client) {
      try {
        localStorage.setItem(THEME_STORAGE_KEY, next)
      } catch {
        // Ignore storage write failures.
      }
      document.documentElement.dataset.lmaTheme = next
      document.documentElement.classList.toggle('dark', dark)
      document.documentElement.classList.toggle('light', !dark)
    }
  }

  return {
    themes,
    activeTheme,
    currentThemeMeta,
    setTheme,
  }
}
