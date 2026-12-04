import assert from 'node:assert/strict'
import { readFileSync } from 'node:fs'
import { resolve } from 'node:path'

// Verify all 16 themes exist in CSS and theme.ts, with vintage-paper as default.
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
  'midnight-indigo',
  'moss-parchment',
  'plum-dusk',
  'roasted-hojicha',
]

for (const id of expectedThemes) {
  assert(css.includes(`data-lma-theme='${id}'`), `main.css missing theme ${id}`)
  assert(themeTs.includes(`id: '${id}'`), `theme.ts missing theme ${id}`)
}

assert(themeTs.includes(`DEFAULT_THEME_ID: ThemeID = 'vintage-paper'`), 'vintage-paper must be default theme')
assert(nuxtCfg.includes(`href: '/favicon.png'`), 'favicon.png head link missing')
assert(nuxtCfg.includes(`type: 'image/png'`), 'favicon.png explicit image/png type missing')

console.log('Theme parity & favicon checks passed (16/16 themes verified).')
