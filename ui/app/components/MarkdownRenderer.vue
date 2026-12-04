<script setup lang="ts">
import { renderSafeMarkdown } from '~/utils/markdown'

const props = withDefaults(defineProps<{
  content: string
  streaming?: boolean
}>(), {
  streaming: false,
})

const renderedHtml = computed(() =>
  renderSafeMarkdown(props.content, { streaming: props.streaming }),
)

async function handleClick(event: MouseEvent) {
  const target = event.target as HTMLElement | null
  const btn = target?.closest<HTMLButtonElement>('button[data-copy-code]')
  if (!btn) return

  const encoded = btn.getAttribute('data-copy-code') || ''
  try {
    await navigator.clipboard.writeText(decodeURIComponent(encoded))
    const prev = btn.textContent
    btn.textContent = 'Copied'
    setTimeout(() => {
      btn.textContent = prev || 'Copy'
    }, 1500)
  } catch {
    btn.textContent = 'Copy failed'
  }
}
</script>

<template>
  <!-- Safe: renderSafeMarkdown escapes all raw HTML and restricts URL protocols -->
  <!-- eslint-disable-next-line vue/no-v-html -->
  <div class="lma-markdown" @click="handleClick" v-html="renderedHtml" />
</template>
