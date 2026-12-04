import {
  THEME_STORAGE_KEY,
  isDarkTheme,
  isThemeID,
  resolveDefaultTheme,
  type ThemeID,
} from '~/types/theme'

function getSavedTheme(): ThemeID | null {
  try {
    const raw = localStorage.getItem(THEME_STORAGE_KEY)
    if (isThemeID(raw)) {
      return raw
    }
  } catch {
    // Ignore storage access errors in restricted environments.
  }
  return null
}

function getSystemTheme(): ThemeID {
  const prefersDark = typeof window !== 'undefined'
    && typeof window.matchMedia === 'function'
    && window.matchMedia('(prefers-color-scheme: dark)').matches
  return resolveDefaultTheme(prefersDark)
}

function applyThemeToDocument(theme: ThemeID) {
  const dark = isDarkTheme(theme)
  const colorMode = useColorMode()
  colorMode.preference = dark ? 'dark' : 'light'
  document.documentElement.dataset.lmaTheme = theme
  document.documentElement.classList.toggle('dark', dark)
  document.documentElement.classList.toggle('light', !dark)
}

export default defineNuxtPlugin(() => {
  const initialTheme = getSavedTheme() ?? getSystemTheme()
  const activeThemeState = useState<ThemeID>('lma-active-theme', () => initialTheme)
  activeThemeState.value = initialTheme
  applyThemeToDocument(initialTheme)

  // Follow OS light/dark changes automatically when the user has not explicitly saved a theme.
  if (typeof window !== 'undefined' && typeof window.matchMedia === 'function') {
    const mediaQuery = window.matchMedia('(prefers-color-scheme: dark)')
    mediaQuery.addEventListener('change', (event) => {
      if (getSavedTheme() !== null) return
      const next = resolveDefaultTheme(event.matches)
      activeThemeState.value = next
      applyThemeToDocument(next)
    })
  }
})
