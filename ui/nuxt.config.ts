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

const noFlashThemeScript = `(function(){try{var k='lma-app-theme';var d=${JSON.stringify(darkThemeIds)};var s=localStorage.getItem(k)||'vintage-paper';var isDark=d.indexOf(s)!==-1;var el=document.documentElement;el.dataset.lmaTheme=s;el.classList.toggle('dark',isDark);el.classList.toggle('light',!isDark);}catch(_e){document.documentElement.dataset.lmaTheme='vintage-paper';}})();`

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

  runtimeConfig: {
    public: {
      apiBase: '',
    },
  },

  app: {
    head: {
      title: 'Local Model Anywhere',
      htmlAttrs: {
        lang: 'en',
        'data-lma-theme': 'vintage-paper',
      },
      meta: [
        { name: 'viewport', content: 'width=device-width, initial-scale=1' },
        {
          name: 'description',
          content: 'Connect your local Ollama models, MCP tools, and private data stores anywhere.',
        },
      ],
      link: [
        { rel: 'icon', type: 'image/png', href: '/favicon.png' },
      ],
      script: [
        { innerHTML: noFlashThemeScript, tagPosition: 'head' },
      ],
    },
  },
})
