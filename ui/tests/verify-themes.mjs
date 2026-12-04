import assert from 'node:assert/strict'
import { readFileSync } from 'node:fs'
import { resolve } from 'node:path'

// Verify all 17 themes exist in CSS and theme.ts, with system Sumi Ink (Light / Dark) as default.
const css = readFileSync(resolve('app/assets/css/main.css'), 'utf8')
const themeTs = readFileSync(resolve('app/types/theme.ts'), 'utf8')
const nuxtCfg = readFileSync(resolve('nuxt.config.ts'), 'utf8')

const expectedThemes = [
  'vintage-paper',
  'cherry-blossom',
  'noir-neon',
  'pastel-lavender',
  'moss-and-stone',
  'warm-monochrome',
  'forest-walk',
  'sunflower-field',
  'midnight-violet',
  'bubblegum-pop',
  'woven-jade',
  'sumi-ink',
  'sumi-ink-light',
  'midnight-indigo',
  'moss-parchment',
  'plum-dusk',
  'roasted-hojicha',
]

for (const id of expectedThemes) {
  assert(css.includes(`data-lma-theme='${id}'`), `main.css missing theme ${id}`)
  assert(themeTs.includes(`id: '${id}'`), `theme.ts missing theme ${id}`)
}

assert(themeTs.includes(`DEFAULT_LIGHT_THEME_ID: ThemeID = 'sumi-ink-light'`), 'sumi-ink-light must be default light theme')
assert(themeTs.includes(`DEFAULT_DARK_THEME_ID: ThemeID = 'sumi-ink'`), 'sumi-ink must be default dark theme')
assert(nuxtCfg.includes(`prefers-color-scheme: dark`), 'no-flash theme script must check prefers-color-scheme: dark')
assert(nuxtCfg.includes(`href: '/favicon.png'`), 'favicon.png head link missing')
assert(nuxtCfg.includes(`type: 'image/png'`), 'favicon.png explicit image/png type missing')

console.log(`Theme parity & favicon checks passed (${expectedThemes.length}/${expectedThemes.length} themes verified).`)
