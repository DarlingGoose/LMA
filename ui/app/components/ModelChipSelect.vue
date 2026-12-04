<script setup lang="ts">
const props = withDefaults(defineProps<{
  modelValue: string[]
  availableModels: string[]
  loading?: boolean
  placeholder?: string
  emptyHint?: string
}>(), {
  loading: false,
  placeholder: 'Search downloaded models…',
  emptyHint: 'No downloaded models found on this connector. Type a model name and press Enter to add it manually.',
})

const emit = defineEmits<{
  'update:modelValue': [value: string[]]
}>()

const query = ref('')
const open = ref(false)
const activeIndex = ref(0)
const inputRef = ref<HTMLInputElement | null>(null)

const filteredModels = computed(() => {
  const q = query.value.trim().toLowerCase()
  const selectedSet = new Set(props.modelValue)
  return props.availableModels.filter((m) => {
    if (selectedSet.has(m)) return false
    return !q || m.toLowerCase().includes(q)
  })
})

const canAddCustom = computed(() => {
  const q = query.value.trim()
  if (!q) return false
  return !props.modelValue.includes(q) && !props.availableModels.includes(q)
})

function addModel(name: string) {
  const clean = name.trim()
  if (!clean || props.modelValue.includes(clean)) return
  emit('update:modelValue', [...props.modelValue, clean])
  query.value = ''
  activeIndex.value = 0
  inputRef.value?.focus()
}

function removeModel(name: string) {
  emit('update:modelValue', props.modelValue.filter(m => m !== name))
}

function selectAllAvailable() {
  const merged = Array.from(new Set([...props.modelValue, ...props.availableModels]))
  emit('update:modelValue', merged)
  query.value = ''
  open.value = false
}

function clearAll() {
  emit('update:modelValue', [])
  query.value = ''
}

function onKeydown(ev: KeyboardEvent) {
  if (ev.key === 'Backspace' && !query.value && props.modelValue.length > 0) {
    removeModel(props.modelValue[props.modelValue.length - 1]!)
    return
  }
  if (ev.key === 'Escape') {
    open.value = false
    return
  }
  if (ev.key === 'ArrowDown') {
    ev.preventDefault()
    open.value = true
    if (filteredModels.value.length > 0) {
      activeIndex.value = (activeIndex.value + 1) % filteredModels.value.length
    }
    return
  }
  if (ev.key === 'ArrowUp') {
    ev.preventDefault()
    open.value = true
    if (filteredModels.value.length > 0) {
      activeIndex.value = (activeIndex.value - 1 + filteredModels.value.length) % filteredModels.value.length
    }
    return
  }
  if (ev.key === 'Enter' || ev.key === ',') {
    ev.preventDefault()
    const picked = filteredModels.value[activeIndex.value]
    if (picked) {
      addModel(picked)
    } else if (canAddCustom.value) {
      addModel(query.value)
    }
  }
}

function onBlur() {
  setTimeout(() => {
    open.value = false
  }, 150)
}
</script>

<template>
  <div class="relative w-full">
    <div
      class="min-h-9 w-full rounded-md border border-default bg-default px-2 py-1.5 flex flex-wrap items-center gap-1.5 focus-within:border-primary transition-colors cursor-text"
      @click="inputRef?.focus()"
    >
      <span
        v-for="model in modelValue"
        :key="model"
        class="inline-flex items-center gap-1 rounded-full bg-primary/15 text-primary border border-primary/25 px-2 py-0.5 text-[11px] font-mono"
      >
        <span>{{ model }}</span>
        <button
          type="button"
          class="hover:text-highlighted focus:outline-none"
          :aria-label="`Remove ${model}`"
          @click.stop="removeModel(model)"
        >
          <UIcon name="i-lucide-x" class="size-3" />
        </button>
      </span>

      <input
        ref="inputRef"
        v-model="query"
        type="text"
        :placeholder="modelValue.length === 0 ? placeholder : 'Add another model…'"
        aria-label="Search and select allowed models"
        class="flex-1 min-w-32 bg-transparent text-xs text-default placeholder:text-dimmed focus:outline-none"
        autocomplete="off"
        @focus="open = true"
        @blur="onBlur"
        @input="open = true; activeIndex = 0"
        @keydown="onKeydown"
      >
    </div>

    <div
      v-if="open"
      role="listbox"
      class="absolute left-0 right-0 z-50 mt-1 rounded-lg border border-muted bg-elevated shadow-md overflow-hidden"
    >
      <div v-if="loading" class="px-3 py-2 text-xs text-muted">
        Loading downloaded models…
      </div>

      <div v-else-if="filteredModels.length === 0 && !canAddCustom" class="px-3 py-2 text-xs text-muted">
        {{ availableModels.length === 0 ? emptyHint : 'All matching downloaded models are selected.' }}
      </div>

      <div v-else class="max-h-48 overflow-y-auto divide-y divide-muted">
        <button
          v-for="(m, idx) in filteredModels"
          :key="m"
          type="button"
          role="option"
          :aria-selected="idx === activeIndex"
          class="w-full text-left px-2.5 py-1.5 text-xs font-mono flex items-center justify-between gap-2 transition-colors"
          :class="idx === activeIndex ? 'bg-accented/60 text-highlighted' : 'hover:bg-muted/60 text-default'"
          @mousedown.prevent="addModel(m)"
        >
          <span class="truncate">{{ m }}</span>
          <span class="text-[10px] font-sans text-muted shrink-0">Downloaded</span>
        </button>

        <button
          v-if="canAddCustom"
          type="button"
          class="w-full text-left px-2.5 py-1.5 text-xs flex items-center justify-between gap-2 hover:bg-muted/60 text-primary"
          @mousedown.prevent="addModel(query)"
        >
          <span>Add custom model <code class="font-mono">{{ query.trim() }}</code></span>
          <UIcon name="i-lucide-plus" class="size-3.5 shrink-0" />
        </button>
      </div>

      <div
        v-if="availableModels.length > 0 || modelValue.length > 0"
        class="border-t border-muted bg-muted/30 px-2.5 py-1.5 flex items-center justify-between gap-2 text-[11px]"
      >
        <button
          v-if="availableModels.length > 0"
          type="button"
          class="text-primary hover:underline"
          @mousedown.prevent="selectAllAvailable"
        >
          Select all ({{ availableModels.length }})
        </button>
        <span v-else />
        <button
          v-if="modelValue.length > 0"
          type="button"
          class="text-muted hover:text-highlighted"
          @mousedown.prevent="clearAll"
        >
          Clear ({{ modelValue.length }})
        </button>
      </div>
    </div>
  </div>
</template>
