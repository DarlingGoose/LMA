import { DEFAULT_THEME_ID, THEME_STORAGE_KEY, isDarkTheme, isThemeID, type ThemeID } from '~/types/theme'

function readSavedTheme(): ThemeID {
  try {
    const raw = localStorage.getItem(THEME_STORAGE_KEY)
    if (isThemeID(raw)) {
      return raw
    }
  } catch {
    // Ignore storage access errors in restricted environments.
  }
  return DEFAULT_THEME_ID
}

export default defineNuxtPlugin(() => {
  const savedTheme = readSavedTheme()
  const dark = isDarkTheme(savedTheme)

  useState<ThemeID>('lma-active-theme', () => savedTheme).value = savedTheme

  const colorMode = useColorMode()
  colorMode.preference = dark ? 'dark' : 'light'

  document.documentElement.dataset.lmaTheme = savedTheme
  document.documentElement.classList.toggle('dark', dark)
  document.documentElement.classList.toggle('light', !dark)
})
