const darkThemeIds = [
  'noir-neon',
  'midnight-violet',
  'woven-jade',
  'sumi-ink',
  'midnight-indigo',
  'moss-parchment',
  'plum-dusk',
  'roasted-hojicha',
]

const noFlashThemeScript = `(function(){try{var k='lma-app-theme';var d=${JSON.stringify(darkThemeIds)};var prefersDark=window.matchMedia&&window.matchMedia('(prefers-color-scheme: dark)').matches;var fallback=prefersDark?'sumi-ink':'sumi-ink-light';var s=localStorage.getItem(k)||fallback;var isDark=d.indexOf(s)!==-1;var el=document.documentElement;el.dataset.lmaTheme=s;el.classList.toggle('dark',isDark);el.classList.toggle('light',!isDark);}catch(_e){var pd=window.matchMedia&&window.matchMedia('(prefers-color-scheme: dark)').matches;var fb=pd?'sumi-ink':'sumi-ink-light';document.documentElement.dataset.lmaTheme=fb;document.documentElement.classList.toggle('dark',pd);document.documentElement.classList.toggle('light',!pd);}})();`

const envProxyTarget = (globalThis as { process?: { env?: Record<string, string | undefined> } }).process?.env?.NUXT_API_PROXY_TARGET
const apiProxyTarget = (envProxyTarget || 'http://127.0.0.1:8079').replace(/\/+$/, '')

export default defineNuxtConfig({
  compatibilityDate: '2025-07-15',
  devtools: { enabled: false },
  modules: ['@nuxt/ui'],
  css: ['~/assets/css/main.css'],
  icon: {
    // Widget definitions arrive at runtime, so static template scanning cannot
    // discover their icons. Bundle the library defaults; other validated icons
    // resolve from the locally installed Lucide and MDI collections.
    clientBundle: {
      icons: ['lucide:clock', 'lucide:eye', 'lucide:play', 'lucide:external-link', 'mdi:music-note'],
    },
    serverBundle: { collections: ['lucide', 'mdi'] },
  },

  ui: {
    fonts: false,
  },

  colorMode: {
    preference: 'light',
    fallback: 'light',
    storageKey: 'lma-color-mode',
  },

  sourcemap: {
    server: false,
    client: false,
  },

  hooks: {
    'vite:extendConfig'(config) {
      if (config.css && 'devSourcemap' in config.css) {
        delete config.css.devSourcemap
      }
    },
  },

  routeRules: {
    '/api/**': { proxy: `${apiProxyTarget}/**` },
    '/user': { proxy: `${apiProxyTarget}/user` },
    '/user/**': { proxy: `${apiProxyTarget}/user/**` },
    '/v1/**': { proxy: `${apiProxyTarget}/v1/**` },
  },

  runtimeConfig: {
    public: {
      apiBase: '',
      siteUrl: '',
      appVersion: 'dev',
      appCommit: 'none',
      appBuildDate: 'unknown',
    },
  },

  app: {
    head: {
      title: 'Local Model Anywhere',
      htmlAttrs: {
        lang: 'en',
      },
      meta: [
        { name: 'viewport', content: 'width=device-width, initial-scale=1, interactive-widget=resizes-content' },
        {
          name: 'description',
          content: 'Connect your local Ollama models, MCP tools, and private data stores anywhere.',
        },
        { name: 'theme-color', content: '#f3f5f4', media: '(prefers-color-scheme: light)' },
        { name: 'theme-color', content: '#151719', media: '(prefers-color-scheme: dark)' },
      ],
      link: [
        { rel: 'icon', type: 'image/png', href: '/favicon.png' },
        { rel: 'apple-touch-icon', href: '/favicon.png' },
      ],
      script: [
        { innerHTML: noFlashThemeScript, tagPosition: 'head' },
      ],
    },
  },
})
