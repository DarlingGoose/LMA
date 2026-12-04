import { computed, toValue, type MaybeRefOrGetter } from 'vue'

export interface PageSeoOptions {
  title: MaybeRefOrGetter<string>
  description: MaybeRefOrGetter<string>
  path?: MaybeRefOrGetter<string>
  type?: MaybeRefOrGetter<'website' | 'article'>
  section?: MaybeRefOrGetter<string | undefined>
}

const SITE_NAME = 'Local Model Anywhere'
const DEFAULT_IMAGE_PATH = '/local-model-anywhere.png'
const DEFAULT_IMAGE_ALT = 'Local Model Anywhere logo'

export function usePageSeo(options: PageSeoOptions) {
  const route = useRoute()
  const config = useRuntimeConfig()
  const requestUrl = useRequestURL()

  const origin = computed(() => {
    const configured = typeof config.public.siteUrl === 'string' ? config.public.siteUrl.trim() : ''
    if (configured) {
      return configured.replace(/\/+$/, '')
    }
    return requestUrl.origin
  })

  const canonicalUrl = computed(() => {
    const rawPath = toValue(options.path) ?? route.path
    const normalizedPath = rawPath.startsWith('/') ? rawPath : `/${rawPath}`
    return `${origin.value}${normalizedPath}`
  })

  const imageUrl = computed(() => `${origin.value}${DEFAULT_IMAGE_PATH}`)
  const title = computed(() => toValue(options.title))
  const description = computed(() => toValue(options.description))
  const ogType = computed(() => toValue(options.type) ?? 'website')
  const section = computed(() => toValue(options.section))

  useSeoMeta({
    title,
    description,
    ogSiteName: SITE_NAME,
    ogTitle: title,
    ogDescription: description,
    ogType,
    ogUrl: canonicalUrl,
    ogImage: imageUrl,
    ogImageAlt: DEFAULT_IMAGE_ALT,
    twitterCard: 'summary',
    twitterTitle: title,
    twitterDescription: description,
    twitterImage: imageUrl,
    twitterImageAlt: DEFAULT_IMAGE_ALT,
    articleSection: section,
  })

  useHead(() => ({
    link: [
      { rel: 'canonical', href: canonicalUrl.value },
    ],
  }))
}
