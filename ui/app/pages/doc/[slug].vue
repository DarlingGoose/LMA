<script setup lang="ts">
import { DOC_GUIDES, getAdjacentGuides, getDocGuide } from '~/data/docs'

definePageMeta({
  layout: 'docs',
  alias: ['/docs/:slug'],
})

const route = useRoute()

const slug = computed(() => {
  const raw = route.params.slug
  return Array.isArray(raw) ? raw[0] || '' : String(raw || '')
})

const guide = computed(() => getDocGuide(slug.value))
const adjacent = computed(() => getAdjacentGuides(slug.value))
const relatedGuides = computed(() =>
  (guide.value?.relatedSlugs || [])
    .map(s => getDocGuide(s))
    .filter((g): g is NonNullable<typeof g> => Boolean(g)),
)

usePageSeo({
  title: () => guide.value
    ? `${guide.value.title} — LMA Docs`
    : 'Guide Not Found — LMA Docs',
  description: () => guide.value
    ? guide.value.summary
    : 'Browse Local Model Anywhere documentation and starter guides.',
  path: () => guide.value ? `/doc/${guide.value.slug}` : '/doc',
  type: () => guide.value ? 'article' : 'website',
  section: () => guide.value?.category,
})
</script>

<template>
  <div class="pb-8">
    <!-- Not found fallback -->
    <div v-if="!guide" class="lma-panel p-6 sm:p-8 space-y-5">
      <div class="flex items-center gap-3">
        <div class="p-2.5 rounded-lg bg-muted text-muted">
          <UIcon name="i-lucide-file-question" class="size-6" />
        </div>
        <div>
          <h1 class="text-xl font-semibold text-highlighted">
            Guide not found
          </h1>
          <p class="text-sm text-muted">
            No documentation guide exists for <code class="px-1.5 py-0.5 rounded bg-muted text-xs">/doc/{{ slug }}</code> yet.
          </p>
        </div>
      </div>

      <div class="flex flex-wrap gap-2">
        <UButton
          to="/doc"
          color="primary"
          icon="i-lucide-arrow-left"
          label="Back to About &amp; Docs"
        />
        <UButton
          to="/doc/getting-started"
          color="neutral"
          variant="outline"
          icon="i-lucide-rocket"
          label="Quickstart guide"
        />
      </div>

      <div class="pt-4 border-t border-muted space-y-2">
        <p class="text-xs font-semibold uppercase tracking-wider text-muted">
          Available guide stubs
        </p>
        <div class="flex flex-wrap gap-2">
          <UButton
            v-for="item in DOC_GUIDES"
            :key="item.slug"
            :to="`/doc/${item.slug}`"
            :icon="item.icon"
            :label="item.title"
            color="neutral"
            variant="soft"
            size="xs"
          />
        </div>
      </div>
    </div>

    <!-- Guide content -->
    <article v-else class="space-y-6">
      <!-- Breadcrumb -->
      <nav class="flex items-center flex-wrap gap-1.5 text-xs text-muted" aria-label="Breadcrumb">
        <NuxtLink to="/doc" class="hover:text-primary transition-colors">
          About &amp; Docs
        </NuxtLink>
        <UIcon name="i-lucide-chevron-right" class="size-3.5" />
        <span>{{ guide.category }}</span>
        <UIcon name="i-lucide-chevron-right" class="size-3.5" />
        <span class="text-default font-medium">{{ guide.title }}</span>
      </nav>

      <!-- Header -->
      <header class="space-y-3">
        <div class="flex flex-wrap items-center gap-2">
          <UBadge color="primary" variant="soft" size="sm">
            {{ guide.category }}
          </UBadge>
          <UBadge
            v-if="guide.status === 'stub'"
            color="warning"
            variant="soft"
            size="sm"
            icon="i-lucide-construction"
          >
            Guide Stub
          </UBadge>
          <span class="text-xs text-muted">{{ guide.readingTime }}</span>
        </div>

        <div class="flex items-start gap-3">
          <div class="p-2.5 rounded-xl bg-elevated border border-muted text-primary shrink-0 mt-0.5">
            <UIcon :name="guide.icon" class="size-6" />
          </div>
          <div class="space-y-1.5 min-w-0">
            <h1 class="text-2xl sm:text-3xl font-semibold tracking-tight text-highlighted">
              {{ guide.title }}
            </h1>
            <p class="text-sm sm:text-base text-muted leading-relaxed">
              {{ guide.summary }}
            </p>
          </div>
        </div>
      </header>

      <!-- Stub notice & planned sections -->
      <UAlert
        v-if="guide.status === 'stub'"
        color="info"
        variant="soft"
        icon="i-lucide-book-dashed"
        title="Documentation stub"
        description="This guide is a starter stub outlining the key commands and planned sections. Full walkthroughs and examples will be expanded here."
      />

      <!-- Starter markdown content -->
      <section class="lma-panel p-5 sm:p-7">
        <MarkdownRenderer :content="guide.markdown" />
      </section>

      <!-- Planned topics checklist (shown only for unfinished stub guides) -->
      <section v-if="guide.status === 'stub' && guide.plannedTopics.length" class="rounded-xl border border-muted bg-elevated p-5 space-y-3">
        <div class="flex items-center gap-2">
          <UIcon name="i-lucide-list-checks" class="size-4 text-primary" />
          <h2 class="text-sm font-semibold text-highlighted">
            Planned topics for this guide
          </h2>
        </div>
        <ul class="space-y-2 text-sm text-muted">
          <li
            v-for="topic in guide.plannedTopics"
            :key="topic"
            class="flex items-start gap-2"
          >
            <UIcon name="i-lucide-circle-dashed" class="size-4 text-muted shrink-0 mt-0.5" />
            <span>{{ topic }}</span>
          </li>
        </ul>
      </section>

      <!-- Related guides -->
      <section v-if="relatedGuides.length" class="space-y-2.5">
        <h2 class="text-xs font-semibold uppercase tracking-wider text-muted">
          Related guides
        </h2>
        <div class="grid grid-cols-1 sm:grid-cols-2 gap-3">
          <NuxtLink
            v-for="rel in relatedGuides"
            :key="rel.slug"
            :to="`/doc/${rel.slug}`"
            class="rounded-xl border border-muted bg-elevated p-3.5 hover:border-accented hover:bg-muted/40 transition-colors flex items-start gap-2.5"
          >
            <UIcon :name="rel.icon" class="size-4 text-primary shrink-0 mt-0.5" />
            <div class="min-w-0">
              <p class="text-sm font-medium text-highlighted truncate">
                {{ rel.title }}
              </p>
              <p class="text-xs text-muted line-clamp-2 mt-0.5">
                {{ rel.summary }}
              </p>
            </div>
          </NuxtLink>
        </div>
      </section>

      <!-- Prev / Next navigation -->
      <nav
        class="pt-4 border-t border-muted grid grid-cols-1 sm:grid-cols-2 gap-3"
        aria-label="Guide pagination"
      >
        <NuxtLink
          v-if="adjacent.prev"
          :to="`/doc/${adjacent.prev.slug}`"
          class="rounded-xl border border-muted bg-elevated p-3.5 hover:border-accented transition-colors flex items-center gap-3"
        >
          <UIcon name="i-lucide-arrow-left" class="size-4 text-muted shrink-0" />
          <div class="min-w-0">
            <p class="text-xs text-muted">Previous</p>
            <p class="text-sm font-medium text-highlighted truncate">
              {{ adjacent.prev.title }}
            </p>
          </div>
        </NuxtLink>
        <NuxtLink
          v-else
          to="/doc"
          class="rounded-xl border border-muted bg-elevated p-3.5 hover:border-accented transition-colors flex items-center gap-3"
        >
          <UIcon name="i-lucide-arrow-left" class="size-4 text-muted shrink-0" />
          <div class="min-w-0">
            <p class="text-xs text-muted">Overview</p>
            <p class="text-sm font-medium text-highlighted truncate">
              About Local Model Anywhere
            </p>
          </div>
        </NuxtLink>

        <NuxtLink
          v-if="adjacent.next"
          :to="`/doc/${adjacent.next.slug}`"
          class="rounded-xl border border-muted bg-elevated p-3.5 hover:border-accented transition-colors flex items-center justify-end gap-3 text-right"
        >
          <div class="min-w-0">
            <p class="text-xs text-muted">Next</p>
            <p class="text-sm font-medium text-highlighted truncate">
              {{ adjacent.next.title }}
            </p>
          </div>
          <UIcon name="i-lucide-arrow-right" class="size-4 text-muted shrink-0" />
        </NuxtLink>
      </nav>
    </article>
  </div>
</template>
