export interface ThemeDefinition {
  readonly id: ThemeID
  readonly name: string
  readonly description?: string
  readonly colors: readonly string[]
  readonly tags: readonly string[]
  readonly dark: boolean
}

export const themes = [
  {
    id: 'vintage-paper',
    name: 'Vintage Paper',
    description: 'Warm archival paper with muted plum-slate ink.',
    colors: ['#c9ada7', '#9a8c98', '#4a4e69', '#22223b', '#f2e9e4'],
    tags: ['vintage', 'muted'],
    dark: false,
  },
  {
    id: 'cherry-blossom',
    name: 'Cherry Blossom',
    description: 'Soft rose-tinted paper with crisp berry accents.',
    colors: ['#ffe5ec', '#ffc2d1', '#ffb3c6', '#ff8fab', '#fb6f92'],
    tags: ['spring', 'pink', 'soft'],
    dark: false,
  },
  {
    id: 'noir-neon',
    name: 'Noir Neon',
    description: 'Deep midnight canvas with luminous magenta highlights.',
    colors: ['#0d0c1d', '#1b1b3a', '#693668', '#a74482', '#f84aa7'],
    tags: ['neon', 'dark', 'synthwave'],
    dark: true,
  },
  {
    id: 'pastel-lavender',
    name: 'Pastel Lavender',
    description: 'Gentle lilac surfaces paired with deep violet ink.',
    colors: ['#e6e0f5', '#cbb8e7', '#b29edb', '#9b85cf', '#806bb8'],
    tags: ['pastel', 'purple', 'soft'],
    dark: false,
  },
  {
    id: 'moss-and-stone',
    name: 'Moss and Stone',
    description: 'Muted sage greens and stone neutrals.',
    colors: ['#3a4a3f', '#5b6e58', '#8a9a83', '#c7c8b7', '#e9ead4'],
    tags: ['nature', 'earthy', 'muted'],
    dark: false,
  },
  {
    id: 'warm-monochrome',
    name: 'Warm Monochrome',
    description: 'Minimal parchment and bronze tones for focused reading.',
    colors: ['#fefae0', '#e4d4b1', '#b8a06b', '#7a6438', '#3d2f15'],
    tags: ['minimal', 'monochrome', 'warm'],
    dark: false,
  },
  {
    id: 'forest-walk',
    name: 'Forest Walk',
    description: 'Sunlit meadow cream with woodland olive accents.',
    colors: ['#283618', '#606c38', '#fefae0', '#dda15e', '#bc6c25'],
    tags: ['nature', 'earthy', 'warm'],
    dark: false,
  },
  {
    id: 'sunflower-field',
    name: 'Sunflower Field',
    description: 'Bright sunlit canvas with golden olive contrast.',
    colors: ['#7b8b3d', '#a3b563', '#ffd23f', '#ee964b', '#3d2914'],
    tags: ['nature', 'summer', 'bright'],
    dark: false,
  },
  {
    id: 'midnight-violet',
    name: 'Midnight Violet',
    description: 'Focused dark indigo-violet workspace.',
    colors: ['#0b0b1a', '#1a1635', '#2d2456', '#7c3aed', '#c4b5fd'],
    tags: ['dark', 'purple', 'focused'],
    dark: true,
  },
  {
    id: 'bubblegum-pop',
    name: 'Bubblegum Pop',
    description: 'Playful warm pastel canvas with plum contrast.',
    colors: ['#ffadad', '#ffd6a5', '#fdffb6', '#caffbf', '#a0c4ff'],
    tags: ['pastel', 'playful', 'bright'],
    dark: false,
  },
  {
    id: 'woven-jade',
    name: 'Woven Jade',
    description: 'Calm dark evergreen surfaces with soft jade accents.',
    colors: ['#111C18', '#1D2C25', '#E4ECE5', '#A8B9AE', '#83B69D', '#D49A6A'],
    tags: ['organic', 'calm', 'dark'],
    dark: true,
  },
  {
    id: 'sumi-ink',
    name: 'Sumi Ink',
    description: 'Neutral charcoal with soft jade accents for everyday work. System dark default.',
    colors: ['#151719', '#202428', '#E7E9E7', '#A8B1B0', '#8AC6AC', '#D6B27D'],
    tags: ['default', 'neutral', 'everyday', 'dark'],
    dark: true,
  },
  {
    id: 'sumi-ink-light',
    name: 'Sumi Ink Light',
    description: 'Crisp neutral washi paper with deep charcoal ink and jade accents. System light default.',
    colors: ['#F3F5F4', '#FBFCFB', '#1B2022', '#515D5A', '#2D6A57', '#D5DFDB'],
    tags: ['default', 'neutral', 'everyday', 'light'],
    dark: false,
  },
  {
    id: 'midnight-indigo',
    name: 'Midnight Indigo',
    description: 'Cool slate-indigo dark palette built for technical sessions.',
    colors: ['#111827', '#1C2638', '#E5EAF4', '#A7B4CA', '#91B6E8', '#9CCFBC'],
    tags: ['cool', 'workspace', 'dark'],
    dark: true,
  },
  {
    id: 'moss-parchment',
    name: 'Moss & Parchment',
    description: 'Deep olive dark mode with warm cream typography.',
    colors: ['#191D16', '#252D21', '#E9E9D9', '#B1BAA4', '#B2CA91', '#D7B582'],
    tags: ['earthy', 'olive', 'dark'],
    dark: true,
  },
  {
    id: 'plum-dusk',
    name: 'Plum Dusk',
    description: 'Soft dusk purple surfaces with lavender highlights.',
    colors: ['#211B28', '#302738', '#EDE5F0', '#BEB0C7', '#C7A9DF', '#E3B2A4'],
    tags: ['purple', 'expressive', 'dark'],
    dark: true,
  },
  {
    id: 'roasted-hojicha',
    name: 'Roasted Hojicha',
    description: 'Warm roasted brown and cream for evening sessions.',
    colors: ['#211B18', '#302722', '#EEE5DA', '#C4B2A4', '#D9B38C', '#9CC3AD'],
    tags: ['warm', 'evening', 'dark'],
    dark: true,
  },
] as const

export type ThemeID = (typeof themes)[number]['id']

export const DEFAULT_LIGHT_THEME_ID: ThemeID = 'sumi-ink-light'
export const DEFAULT_DARK_THEME_ID: ThemeID = 'sumi-ink'
export const DEFAULT_THEME_ID: ThemeID = DEFAULT_LIGHT_THEME_ID
export const THEME_STORAGE_KEY = 'lma-app-theme'

export function resolveDefaultTheme(prefersDark: boolean): ThemeID {
  return prefersDark ? DEFAULT_DARK_THEME_ID : DEFAULT_LIGHT_THEME_ID
}

export function isThemeID(value: string | null | undefined): value is ThemeID {
  return themes.some(theme => theme.id === value)
}

export function isDarkTheme(id: ThemeID): boolean {
  return themes.find(theme => theme.id === id)?.dark ?? false
}
