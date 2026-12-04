<script setup lang="ts">
const props = withDefaults(defineProps<{
  username?: string
  avatarUrl?: string
  size?: 'xs' | 'sm' | 'md' | 'lg'
}>(), {
  username: '',
  avatarUrl: '',
  size: 'sm',
})

const api = useApi()
const imgError = ref(false)

watch(() => props.avatarUrl, () => {
  imgError.value = false
})

const resolvedSrc = computed(() =>
  props.avatarUrl ? api.resolveUrl(props.avatarUrl) : '',
)

const initials = computed(() => {
  const name = (props.username || '?').trim()
  return name.slice(0, 2).toUpperCase()
})

const sizeClass = computed(() => {
  if (props.size === 'xs') return 'size-5 text-[10px]'
  if (props.size === 'md') return 'size-9 text-xs'
  if (props.size === 'lg') return 'size-14 text-base'
  return 'size-6 text-[11px]'
})
</script>

<template>
  <span
    :class="[sizeClass, 'inline-flex items-center justify-center rounded-full overflow-hidden shrink-0 border border-muted bg-accented text-highlighted font-semibold select-none']"
  >
    <img
      v-if="resolvedSrc && !imgError"
      :src="resolvedSrc"
      :alt="username ? `${username} profile picture` : 'Profile picture'"
      class="size-full object-cover"
      @error="imgError = true"
    >
    <span v-else aria-hidden="true">{{ initials }}</span>
  </span>
</template>
