# Theme Parity Inventory & Visual Checklist

LMA's frontend (`ui/`) implements all 16 user-selectable semantic themes inspired by the `jpn-learning` palette set in original Apache-2.0 CSS (`ui/app/assets/css/main.css`), with `vintage-paper` as the reference default.

## No-Flash Hydration & Color-Mode Isolation

- `ui/nuxt.config.ts` injects a synchronous inline `<script>` in `<head>` that reads `localStorage.getItem('lma-app-theme')` (falling back to `'vintage-paper'`) and sets `document.documentElement.dataset.lmaTheme` plus the `dark`/`light` class before first paint.
- `ui/app/plugins/theme.client.ts` synchronizes `useState('lma-active-theme')` and `useColorMode().preference` on client startup.
- `ui/app/assets/css/main.css` binds Tailwind's `@custom-variant dark` strictly to the 8 dark LMA theme IDs so OS-level dark mode never flips light themes.
- All components consume Nuxt UI v4 semantic tokens (`bg-default`, `bg-elevated`, `bg-muted`, `bg-accented`, `text-default`, `text-highlighted`, `text-muted`, `border-default`, `border-muted`, `primary`, `success`, `warning`, `error`, `info`) mapped from `--lma-*` variables.

## 16-Theme Parity Inventory

| Theme ID | Display Name | Mode | Reference Default | Primary Accent | Surface / Canvas Contrast Check |
| --- | --- | --- | --- | --- | --- |
| `vintage-paper` | Vintage Paper | Light | Yes | `#56516f` | Verified (`#fffaf7` / `#f4eeea` / `#282539`) |
| `cherry-blossom` | Cherry Blossom | Light | No | `#ad315e` | Verified (`#fffafd` / `#fff5f7` / `#48263a`) |
| `noir-neon` | Noir Neon | Dark | No | `#ef64b2` | Verified (`#211b35` / `#0c0b19` / `#f8edf7`) |
| `pastel-lavender` | Pastel Lavender | Light | No | `#66509d` | Verified (`#fffaff` / `#f5f1fc` / `#302442`) |
| `moss-and-stone` | Moss and Stone | Light | No | `#405a42` | Verified (`#fbfcf5` / `#eff1e6` / `#253629`) |
| `warm-monochrome` | Warm Monochrome | Light | No | `#795826` | Verified (`#fffcf5` / `#faf5e8` / `#3c2d19`) |
| `forest-walk` | Forest Walk | Light | No | `#50652d` | Verified (`#fffdf5` / `#f9f6e8` / `#27331a`) |
| `sunflower-field` | Sunflower Field | Light | No | `#5b6522` | Verified (`#fffdf5` / `#fffbea` / `#312c17`) |
| `midnight-violet` | Midnight Violet | Dark | No | `#a78bfa` | Verified (`#241d42` / `#0e0b1d` / `#f4efff`) |
| `bubblegum-pop` | Bubblegum Pop | Light | No | `#7c477e` | Verified (`#fffefd` / `#fff8f1` / `#38263e`) |
| `woven-jade` | Woven Jade | Dark | No | `#83b69d` | Verified (`#1d2c25` / `#111c18` / `#e4ece5`) |
| `sumi-ink` | Sumi Ink | Dark | No | `#8ac6ac` | Verified (`#202428` / `#151719` / `#e7e9e7`) |
| `midnight-indigo` | Midnight Indigo | Dark | No | `#91b6e8` | Verified (`#1c2638` / `#111827` / `#e5eaf4`) |
| `moss-parchment` | Moss & Parchment | Dark | No | `#b2ca91` | Verified (`#252d21` / `#191d16` / `#e9e9d9`) |
| `plum-dusk` | Plum Dusk | Dark | No | `#c7a9df` | Verified (`#302738` / `#211b28` / `#ede5f0`) |
| `roasted-hojicha` | Roasted Hojicha | Dark | No | `#d9b38c` | Verified (`#302722` / `#211b18` / `#eee5da`) |

## Component-Level Visual & Accessibility Checks

- **Top bar & brand mark (`BrandMark.vue`, `layouts/default.vue`)**: Uses `/local-model-anywhere.svg` with `aspect-square object-contain` and explicit accessible `alt`, plus `/favicon.png` linked with `type="image/png"`.
- **Connector Activity Indicator (`ConnectorActivityIndicator.vue`)**: Visible on desktop and mobile; announces state changes via `role="status" aria-live="polite"`; displays `Stale` badge on SSE disconnect.
- **Chat Markdown (`MarkdownRenderer.vue`)**: Headings, lists, tables, blockquotes, links, and fenced code blocks with copy buttons inherit `--ui-*` tokens cleanly across all 16 themes; raw HTML and `javascript:` / `data:` URLs are escaped or blocked.
- **Settings Theme Picker (`/settings?tab=appearance`)**: Displays all 16 palettes with color swatches, Light/Dark badges, `aria-pressed` state, and instant persistence across page reload.
