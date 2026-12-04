<script setup lang="ts">
const props = withDefaults(defineProps<{
  modelValue: string
  placeholder?: string
  size?: 'xs' | 'sm' | 'md'
  ariaLabel?: string
  prefixAt?: boolean
}>(), {
  placeholder: '@username or exact username',
  size: 'sm',
  ariaLabel: 'Username',
  prefixAt: true,
})

const emit = defineEmits<{
  'update:modelValue': [value: string]
}>()

const api = useApi()
const results = ref<Array<{ username: string }>>([])
const open = ref(false)
const loading = ref(false)
const activeIndex = ref(0)
let timer: ReturnType<typeof setTimeout> | null = null

async function runSearch(raw: string) {
  const trimmed = raw.trim()
  const clean = trimmed.replace(/^@/, '')
  if (!trimmed) {
    results.value = []
    open.value = false
    return
  }
  loading.value = true
  try {
    const res = await api.request<{ users?: Array<{ username: string }> }>('/v1/users/search', {
      query: { q: clean },
    })
    results.value = res.users ?? []
    activeIndex.value = 0
    open.value = results.value.length > 0
  } catch {
    results.value = []
    open.value = false
  } finally {
    loading.value = false
  }
}

function onUpdate(val: string) {
  emit('update:modelValue', val)
  if (timer) clearTimeout(timer)
  timer = setTimeout(() => runSearch(val), 150)
}

function selectUser(username: string) {
  emit('update:modelValue', props.prefixAt ? `@${username}` : username)
  results.value = []
  open.value = false
}

function onKeydown(ev: KeyboardEvent) {
  if (!open.value || results.value.length === 0) return
  if (ev.key === 'ArrowDown') {
    ev.preventDefault()
    activeIndex.value = (activeIndex.value + 1) % results.value.length
  } else if (ev.key === 'ArrowUp') {
    ev.preventDefault()
    activeIndex.value = (activeIndex.value - 1 + results.value.length) % results.value.length
  } else if (ev.key === 'Enter' || ev.key === 'Tab') {
    const picked = results.value[activeIndex.value]
    if (picked) {
      ev.preventDefault()
      selectUser(picked.username)
    }
  } else if (ev.key === 'Escape') {
    open.value = false
  }
}

function onFocus() {
  if (props.modelValue.trim()) {
    runSearch(props.modelValue)
  }
}

function onBlur() {
  // Delay closing so mousedown/click on a suggestion registers first.
  setTimeout(() => {
    open.value = false
  }, 150)
}

onBeforeUnmount(() => {
  if (timer) clearTimeout(timer)
})
</script>

<template>
  <div class="relative w-full">
    <UInput
      :model-value="modelValue"
      :placeholder="placeholder"
      :size="size"
      :aria-label="ariaLabel"
      class="w-full"
      autocomplete="off"
      @update:model-value="onUpdate"
      @keydown="onKeydown"
      @focus="onFocus"
      @blur="onBlur"
    />

    <div
      v-if="open && results.length > 0"
      role="listbox"
      class="absolute left-0 right-0 z-50 mt-1 max-h-52 overflow-y-auto rounded-lg border border-muted bg-elevated shadow-md divide-y divide-muted"
    >
      <button
        v-for="(u, idx) in results"
        :key="u.username"
        type="button"
        role="option"
        :aria-selected="idx === activeIndex"
        class="w-full text-left px-2.5 py-1.5 text-xs flex items-center justify-between gap-2 transition-colors"
        :class="idx === activeIndex ? 'bg-accented/60 text-highlighted' : 'hover:bg-muted/60 text-default'"
        @mousedown.prevent="selectUser(u.username)"
      >
        <span class="flex items-center gap-2 min-w-0">
          <UserAvatar :username="u.username" size="xs" />
          <span class="font-medium truncate">@{{ u.username }}</span>
        </span>
        <span class="text-[11px] text-muted shrink-0">Public</span>
      </button>
    </div>
  </div>
</template>
