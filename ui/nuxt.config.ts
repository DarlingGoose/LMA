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

export default defineNuxtConfig({
  compatibilityDate: '2025-07-15',
  devtools: { enabled: false },
  modules: ['@nuxt/ui'],
  css: ['~/assets/css/main.css'],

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
    '/api/**': { proxy: 'http://127.0.0.1:8079/**' },
    '/user': { proxy: 'http://127.0.0.1:8079/user' },
    '/user/**': { proxy: 'http://127.0.0.1:8079/user/**' },
    '/v1/**': { proxy: 'http://127.0.0.1:8079/v1/**' },
  },

  runtimeConfig: {
    public: {
      apiBase: '',
      siteUrl: '',
    },
  },

  app: {
    head: {
      title: 'Local Model Anywhere',
      htmlAttrs: {
        lang: 'en',
      },
      meta: [
        { name: 'viewport', content: 'width=device-width, initial-scale=1' },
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
